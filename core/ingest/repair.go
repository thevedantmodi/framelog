package ingest

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/thevedantmodi/framelog/core/activity"
	"github.com/thevedantmodi/framelog/core/backup"
	"github.com/thevedantmodi/framelog/core/config"
	"github.com/thevedantmodi/framelog/core/db"
	"github.com/thevedantmodi/framelog/core/hasher"
	"github.com/thevedantmodi/framelog/core/logging"
)

// RepairResult counts what RepairPhotos did.
type RepairResult struct {
	Repaired, Failed int
}

// RepairPhotos replaces the copies the library check found damaged with the
// good copy from the other place, library or backup drive. expected is how many
// the user was shown; any other number changes nothing. Both copies are read
// again first, so an out-of-date result can't replace a good file, and the
// damaged file goes to the Trash.
//
// It shares RunIngest's running flag and, being a direct request, also works
// while paused.
func (p *Pipeline) RepairPhotos(expected int) (RepairResult, error) {
	if p.Activity.Snapshot().Phase != activity.PhaseIdle || !p.TryAcquire() {
		return RepairResult{}, ErrIngestAlreadyRunning
	}
	defer p.Release()

	backupPath := p.getBackupPath()
	if backupPath == "" || !backup.IsDriveMounted(backupPath) {
		return RepairResult{}, ErrBackupNotMounted
	}
	if p.TrashPath == "" {
		return RepairResult{}, ErrTrashUnavailable
	}
	root := backup.DestDir(backupPath)
	problems, err := db.CopyProblems(p.DB, root, -1)
	if err != nil {
		return RepairResult{}, err
	}
	var damaged []db.CopyProblem
	for _, c := range problems {
		if c.Repairable {
			damaged = append(damaged, c)
		}
	}
	if len(damaged) != expected {
		return RepairResult{}, ErrSelectionChanged
	}

	var res RepairResult
	for _, c := range damaged {
		if err := p.repairCopy(c, root); err != nil {
			res.Failed++
			p.Logger.Log(logging.PrefixCore, fmt.Sprintf("not repaired: %s (%s): %v", c.ImportedPath, c.Place, err))
			if !backup.IsDriveMounted(backupPath) {
				res.Failed = len(damaged) - res.Repaired
				break
			}
			continue
		}
		res.Repaired++
		if err := db.SetCopyState(p.DB, c.Hash, c.Place, db.CopyOK, time.Now()); err != nil {
			return res, err
		}
	}
	p.Logger.Log(logging.PrefixCore, fmt.Sprintf(
		"repaired %d damaged file(s) from their other copy (%d failed)", res.Repaired, res.Failed))
	return res, nil
}

// repairCopy replaces one damaged file. The new copy is complete, synced and
// read back before the damaged one moves aside, and the damaged one is put back
// if it can't go to the Trash. Killed anywhere, a file with the photo's name or
// with "(damaged)" added is still there.
func (p *Pipeline) repairCopy(c db.CopyProblem, backupRoot string) (err error) {
	rel, err := filepath.Rel(p.OriginalsPath, c.ImportedPath)
	if err != nil || strings.HasPrefix(rel, "..") {
		return ErrOutsideLibrary
	}
	bad, good := c.ImportedPath, filepath.Join(backupRoot, rel)
	if c.Place != db.PlaceLibrary {
		bad, good = good, bad
	}
	if h, err := hasher.HashFile(bad); err == nil && h == c.Hash {
		return nil // read fine this time
	}
	fi, err := os.Stat(good)
	if err != nil {
		return err
	}

	tmp := filepath.Join(filepath.Dir(bad), config.PartialName(filepath.Base(bad)))
	defer os.Remove(tmp) //nolint:errcheck — gone already after a repair
	if err := copySynced(good, tmp); err != nil {
		return err
	}
	if h, err := hasher.HashFile(tmp); err != nil {
		return err
	} else if h != c.Hash {
		return errors.New("the other copy doesn’t match the imported photo either")
	}
	// The same time as its other copy, or the next backup would see a change.
	if err := os.Chtimes(tmp, fi.ModTime(), fi.ModTime()); err != nil {
		return err
	}

	ext := filepath.Ext(bad)
	aside := strings.TrimSuffix(bad, ext) + " (damaged)" + ext
	if exists(aside) {
		return fmt.Errorf("%s is in the way", aside)
	}
	if err := os.Rename(bad, aside); err != nil {
		return err
	}
	if err := os.Rename(tmp, bad); err != nil {
		return errors.Join(err, os.Rename(aside, bad))
	}
	if err := syncDir(filepath.Dir(bad)); err != nil {
		return err
	}
	out, terr := exec.Command(p.TrashPath, aside).CombinedOutput()
	if exists(aside) {
		return errors.Join(fmt.Errorf("the damaged file can’t go to the Trash: %v: %s",
			terr, strings.TrimSpace(string(out))), os.Rename(aside, bad))
	}
	// Unplugged just now, everything on the drive looks gone.
	if !exists(bad) {
		return errors.New("the drive was disconnected")
	}
	p.Logger.Log(logging.PrefixCore, "repaired "+bad)
	return nil
}

// copySynced copies src to dst and flushes it to the disk.
func copySynced(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	return errors.Join(err, out.Close())
}
