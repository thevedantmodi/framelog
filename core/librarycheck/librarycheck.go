// Package librarycheck re-reads the library and its backup in the background
// and compares every photo with the SHA-256 recorded when it was imported, so
// a file that went bad on a disk is found while the other copy is still good
// (PROTOCOL.md §15). It only reads; ingest.RepairPhotos does the replacing.
//
// Each copy's result is stored on its own, so a check has no beginning or end
// to lose: stopped by a restart, a card or an unplugged drive, it goes on with
// whatever is still due.
package librarycheck

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/thevedantmodi/framelog/core/backup"
	"github.com/thevedantmodi/framelog/core/cardverify"
	"github.com/thevedantmodi/framelog/core/db"
	"github.com/thevedantmodi/framelog/core/logging"
)

// ErrPaused is returned by Request while Framelog is paused.
var ErrPaused = errors.New("ingest_paused")

const (
	// maxAge is how old a copy's last check may get.
	maxAge = 30 * 24 * time.Hour
	// driveSettle is how long a drive must have been connected before it is
	// checked unasked. macOS won't eject a drive with an open file on it, and
	// a drive plugged in just for a card is about to be ejected.
	driveSettle = 30 * time.Minute
	// stopFor is how long Stop holds off the checks nobody asked for.
	stopFor = 24 * time.Hour
)

// Summary is "library_check" in the status response.
type Summary struct {
	Running bool   `json:"running"`
	Place   string `json:"place"` // being read now: library | backup, "" when not running
	Done    int    `json:"done"`
	Total   int    `json:"total"`
	// When the copy checked longest ago was checked; "" until all have been.
	LibraryCheckedAt string `json:"library_checked_at"`
	BackupCheckedAt  string `json:"backup_checked_at"`
	Damaged          int    `json:"damaged"`
	Repairable       int    `json:"repairable"` // of Damaged: the other copy is good
	Changed          int    `json:"changed"`
	LibraryMissing   int    `json:"library_missing"`
	BackupMissing    int    `json:"backup_missing"`
	Error            string `json:"error"` // why the last check could not go on, "" if it could
}

// Checker runs the checks. Set the exported fields before Run.
type Checker struct {
	DB            *sql.DB
	Logger        *logging.Logger
	OriginalsPath string
	BackupPath    func() string // "" = no backup
	// Busy is true while the pipeline works. The check waits for it.
	Busy   func() bool
	Paused func() bool
	// OnACPower gates checks nobody asked for. nil = always.
	OnACPower func() bool
	// Tick is how often to look for due copies (default 1 minute), Wait how
	// often to look whether the pipeline is done (default 1 second).
	Tick, Wait time.Duration
	// ChangeTime is for tests and the simulator, which can't set a real one.
	ChangeTime func(os.FileInfo) time.Time

	mu           sync.Mutex
	sum          Summary
	asked        bool // a check was asked for and has not started
	forced       bool // the running one was asked for
	stopped      bool
	quietUntil   time.Time
	drive        string // backup path seen connected, and since when
	driveSince   time.Time
	kick         chan struct{}
	stop         <-chan struct{}
	powerChecked time.Time
}

func (c *Checker) kicker() chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.kick == nil {
		c.kick = make(chan struct{}, 1)
	}
	return c.kick
}

// Summary returns the current state. It only takes a mutex, so status can use it.
func (c *Checker) Summary() Summary {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sum
}

// Request starts checking every copy now, without waiting for it.
func (c *Checker) Request() error {
	if c.Paused() {
		return ErrPaused
	}
	if err := db.RequestCopyChecks(c.DB); err != nil {
		return err
	}
	c.mu.Lock()
	c.asked, c.stopped, c.quietUntil = true, false, time.Time{}
	c.mu.Unlock()
	select {
	case c.kicker() <- struct{}{}:
	default:
	}
	return nil
}

// Stop ends the running check within moments, and starts none unasked for a day.
func (c *Checker) Stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asked, c.stopped, c.quietUntil = false, true, time.Now().Add(stopFor)
}

// Run checks whatever is due until stop is closed.
func (c *Checker) Run(stop <-chan struct{}) {
	c.stop = stop
	tick := c.Tick
	if tick <= 0 {
		tick = time.Minute
	}
	kick := c.kicker()
	c.Refresh()
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-kick:
		case <-t.C:
		}
		c.pass()
	}
}

// Refresh recounts the results, after a check or a repair.
func (c *Checker) Refresh() {
	root := c.backupRoot()
	bak := ""
	lib, err := db.OldestCopyCheck(c.DB, db.PlaceLibrary)
	if err == nil && root != "" {
		bak, err = db.OldestCopyCheck(c.DB, root)
	}
	var problems []db.CopyProblem
	if err == nil {
		problems, err = db.CopyProblems(c.DB, root, -1)
	}
	if err != nil {
		c.Logger.Log(logging.PrefixCore, fmt.Sprintf("library check: catalog: %v", err))
		return
	}
	n := map[string]int{}
	for _, p := range problems {
		if p.State == db.CopyMissing && p.Place != db.PlaceLibrary {
			n["not backed up"]++
		} else {
			n[p.State]++
		}
		if p.Repairable {
			n["repairable"]++
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sum.LibraryCheckedAt, c.sum.BackupCheckedAt = lib, bak
	c.sum.Damaged, c.sum.Repairable, c.sum.Changed = n[db.CopyDamaged], n["repairable"], n[db.CopyChanged]
	c.sum.LibraryMissing, c.sum.BackupMissing = n[db.CopyMissing], n["not backed up"]
}

// Problems lists the copies that did not match, damaged ones first.
func (c *Checker) Problems(limit int) ([]db.CopyProblem, error) {
	return db.CopyProblems(c.DB, c.backupRoot(), limit)
}

func (c *Checker) backupRoot() string {
	if p := c.BackupPath(); p != "" {
		return backup.DestDir(p)
	}
	return ""
}

// driveReady reports whether the backup may be read now.
func (c *Checker) driveReady(asked bool) bool {
	path := c.BackupPath()
	c.mu.Lock()
	defer c.mu.Unlock()
	// Before the first backup there is no folder to check.
	if path == "" || !backup.IsDriveMounted(backup.DestDir(path)) {
		c.drive = ""
		return false
	}
	if c.drive != path {
		c.drive, c.driveSince = path, time.Now()
	}
	return asked || time.Since(c.driveSince) >= driveSettle
}

type job struct {
	db.LibraryCopy
	place, path string
}

// pass checks every copy that is due.
func (c *Checker) pass() {
	c.mu.Lock()
	asked, quiet := c.asked, time.Now().Before(c.quietUntil)
	c.stopped = false
	c.mu.Unlock()
	drive := c.driveReady(asked)
	if c.Paused() || c.Busy() || (!asked && quiet) {
		return
	}
	c.mu.Lock()
	c.asked, c.forced = false, asked
	c.mu.Unlock()

	now := time.Now()
	root := c.backupRoot()
	places := []string{db.PlaceLibrary}
	if drive {
		places = append(places, root)
	}
	var jobs []job
	for _, place := range places {
		due, err := db.DueCopies(c.DB, place, now, now.Add(-maxAge))
		if err != nil {
			c.Logger.Log(logging.PrefixCore, fmt.Sprintf("library check: catalog: %v", err))
			return
		}
		for _, d := range due {
			path := d.ImportedPath
			if place != db.PlaceLibrary {
				rel, err := filepath.Rel(c.OriginalsPath, path)
				if err != nil || strings.HasPrefix(rel, "..") {
					continue
				}
				path = filepath.Join(place, rel)
			}
			jobs = append(jobs, job{d, place, path})
		}
	}
	if len(jobs) == 0 {
		c.finish("")
		return
	}
	c.powerChecked = time.Time{}
	if !c.powered() {
		return
	}

	c.Logger.Log(logging.PrefixCore, fmt.Sprintf("library check: reading %d copies", len(jobs)))
	damaged, problem, skip := 0, "", ""
	done := 0
	for i, j := range jobs {
		if j.place == skip {
			continue
		}
		c.mu.Lock()
		c.sum.Running, c.sum.Done, c.sum.Total = true, i, len(jobs)
		c.sum.Place = "library"
		if j.place != db.PlaceLibrary {
			c.sum.Place = "backup"
		}
		c.mu.Unlock()
		if !c.powered() {
			break
		}
		state, err := c.checkOne(j)
		if errors.Is(err, errInterrupted) {
			c.Logger.Log(logging.PrefixCore, fmt.Sprintf("library check: stopped after %d of %d", done, len(jobs)))
			c.finish("")
			return
		}
		if err != nil {
			// The whole place can't be read, which says nothing about its files.
			c.Logger.Log(logging.PrefixCore, fmt.Sprintf("library check: skipping %s: %v", j.place, err))
			skip, problem = j.place, "Couldn’t read "+filepath.Dir(j.place)
			if j.place == db.PlaceLibrary {
				problem = "Couldn’t read " + c.OriginalsPath
			}
			continue
		}
		if state != db.CopyOK {
			c.Logger.Log(logging.PrefixCore, fmt.Sprintf("library check: %s: %s", state, j.path))
		}
		if state == db.CopyDamaged {
			damaged++
		}
		if err := db.SetCopyState(c.DB, j.Hash, j.place, state, time.Now()); err != nil {
			c.Logger.Log(logging.PrefixCore, fmt.Sprintf("library check: catalog: %v", err))
			c.finish("")
			return
		}
		done++
	}
	c.Logger.Log(logging.PrefixCore, fmt.Sprintf("library check: read %d copies, %d damaged", done, damaged))
	c.finish(problem)
}

func (c *Checker) finish(problem string) {
	c.mu.Lock()
	c.sum.Running, c.sum.Place, c.sum.Done, c.sum.Total, c.sum.Error = false, "", 0, 0, problem
	c.mu.Unlock()
	c.Refresh()
}

// powered is false on battery, unless the user asked for this check. It runs
// pmset, so once a minute is enough.
func (c *Checker) powered() bool {
	c.mu.Lock()
	asked := c.asked || c.forced
	c.mu.Unlock()
	if asked || c.OnACPower == nil || time.Since(c.powerChecked) < time.Minute {
		return true
	}
	if !c.OnACPower() {
		return false
	}
	c.powerChecked = time.Now()
	return true
}

var errInterrupted = errors.New("interrupted")

// waitTurn returns once the pipeline is idle, or errInterrupted.
func (c *Checker) waitTurn() error {
	wait := c.Wait
	if wait <= 0 {
		wait = time.Second
	}
	for {
		c.mu.Lock()
		stopped := c.stopped
		c.mu.Unlock()
		if stopped || c.Paused() {
			return errInterrupted
		}
		select {
		case <-c.stop:
			return errInterrupted
		default:
		}
		if !c.Busy() {
			return nil
		}
		select {
		case <-c.stop:
			return errInterrupted
		case <-time.After(wait):
		}
	}
}

// checkOne reads one copy. An error other than errInterrupted means its whole
// place can't be read.
func (c *Checker) checkOne(j job) (string, error) {
	for {
		if err := c.waitTurn(); err != nil {
			return "", err
		}
		state, err := c.readCopy(j)
		if err != nil || state == db.CopyOK {
			return state, err
		}
		// A repair or removal may have replaced the file while it was read.
		if c.Busy() {
			continue
		}
		return state, nil
	}
}

func (c *Checker) readCopy(j job) (string, error) {
	// Every file on an unplugged drive looks gone.
	reachable := func() error {
		root := c.OriginalsPath
		if j.place != db.PlaceLibrary {
			root = j.place
		}
		_, err := os.ReadDir(root)
		return err
	}
	hash, fi, err := c.hash(j.path)
	switch {
	case errors.Is(err, errInterrupted):
		return "", err
	case err == nil && hash == j.Hash:
		return db.CopyOK, nil
	}
	if rerr := reachable(); rerr != nil {
		return "", rerr
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return db.CopyMissing, nil
	case errors.Is(err, fs.ErrPermission):
		return "", err
	case err != nil:
		c.Logger.Log(logging.PrefixCore, fmt.Sprintf("library check: %v", err))
		return db.CopyDamaged, nil
	}
	return c.wrongContents(j, fi), nil
}

// wrongContents tells a file that went bad from one an app has saved to: a disk
// going bad changes the contents but no dates. Some apps keep the old
// modification time, so in the library the change time counts too. On the backup
// that is only when it was copied there, and apps don't save to it.
//
// If nothing touched the file since the last check, it was good then, or its
// earlier result stands. Without an earlier check, the import takes its place.
func (c *Checker) wrongContents(j job, fi os.FileInfo) string {
	since, untouched := j.LastCheckedAt, j.LastState
	switch j.LastState {
	case db.CopyOK:
		untouched = db.CopyDamaged
	case "", db.CopyMissing:
		since, untouched = j.ImportTimestamp, db.CopyDamaged
	}
	t, err := time.Parse(time.RFC3339, since)
	if err != nil {
		return db.CopyChanged
	}
	t = t.Add(3 * time.Second) // recorded in whole seconds; exFAT keeps two
	if fi.ModTime().After(t) || (j.place == db.PlaceLibrary && c.changeTime(fi).After(t)) {
		return db.CopyChanged
	}
	return untouched
}

func (c *Checker) changeTime(fi os.FileInfo) time.Time {
	if c.ChangeTime != nil {
		return c.ChangeTime(fi)
	}
	return cardverify.ChangeTime(fi)
}

// hash reads a file, giving way to the pipeline between chunks.
func (c *Checker) hash(path string) (string, os.FileInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", nil, err
	}
	noCache(f)
	h := sha256.New()
	for {
		if err := c.waitTurn(); err != nil {
			return "", nil, err
		}
		_, err := io.CopyN(h, f, 4<<20)
		if err == io.EOF {
			return hex.EncodeToString(h.Sum(nil)), fi, nil
		}
		if err != nil {
			return "", nil, err
		}
	}
}
