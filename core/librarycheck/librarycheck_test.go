package librarycheck

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thevedantmodi/framelog/core/backup"
	"github.com/thevedantmodi/framelog/core/db"
	"github.com/thevedantmodi/framelog/core/logging"
)

type fixture struct {
	*Checker
	t            *testing.T
	drive        string
	conn         *sql.DB
	busy, paused atomic.Bool
	imported     time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	conn, err := db.Open(filepath.Join(dir, "catalog.db"), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := db.InitDB(conn); err != nil {
		t.Fatal(err)
	}
	logger, err := logging.New(filepath.Join(dir, "log"))
	if err != nil {
		t.Fatal(err)
	}
	logger.SetEcho(nil)
	t.Cleanup(func() { logger.Close() })
	f := &fixture{t: t, drive: filepath.Join(dir, "drive"), conn: conn,
		imported: time.Now().Add(-90 * 24 * time.Hour).Truncate(time.Second)}
	f.Checker = &Checker{DB: conn, Logger: logger, OriginalsPath: filepath.Join(dir, "originals"),
		BackupPath: func() string { return f.drive }, Busy: f.busy.Load, Paused: f.paused.Load,
		Wait: time.Millisecond, ChangeTime: os.FileInfo.ModTime}
	return f
}

func (f *fixture) library(name string) string { return filepath.Join(f.OriginalsPath, name) }
func (f *fixture) copyOf(name string) string {
	return filepath.Join(backup.DestDir(f.drive), name)
}

func (f *fixture) write(path, content string, at time.Time) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) add(name string) {
	f.t.Helper()
	sum := sha256.Sum256([]byte(name))
	for _, p := range []string{f.library(name), f.copyOf(name)} {
		f.write(p, name, f.imported)
	}
	if err := db.InsertPhoto(f.conn, db.Photo{Hash: hex.EncodeToString(sum[:]), ImportedPath: f.library(name),
		ImportTimestamp: f.imported.UTC().Format(time.RFC3339)}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) check() Summary {
	f.t.Helper()
	if err := f.Request(); err != nil {
		f.t.Fatal(err)
	}
	f.pass()
	return f.Summary()
}

func (f *fixture) due(place string) int {
	f.t.Helper()
	now := time.Now()
	d, err := db.DueCopies(f.conn, place, now, now.Add(-maxAge))
	if err != nil {
		f.t.Fatal(err)
	}
	return len(d)
}

func TestStates(t *testing.T) {
	f := newFixture(t)
	for _, n := range []string{"good", "rotten", "edited", "gone", "gone-both", "not-backed-up"} {
		f.add(n)
	}
	f.write(f.library("rotten"), "r0tten", f.imported)
	f.write(f.library("edited"), "edited more", time.Now())
	os.Remove(f.library("gone"))
	os.Remove(f.library("gone-both"))
	os.Remove(f.copyOf("gone-both"))
	os.Remove(f.copyOf("not-backed-up"))

	got := f.check()
	if got.LibraryCheckedAt == "" || got.BackupCheckedAt == "" {
		t.Errorf("everything was checked, yet no date: %+v", got)
	}
	got.LibraryCheckedAt, got.BackupCheckedAt = "", ""
	if want := (Summary{Damaged: 1, Repairable: 1, Changed: 1, LibraryMissing: 2, BackupMissing: 1}); got != want {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	problems, err := f.Problems(-1)
	if err != nil || len(problems) != 5 || problems[0].ImportedPath != f.library("rotten") {
		t.Errorf("problems = %+v, %v", problems, err)
	}

	// Both copies bad: nothing to repair from.
	f.write(f.copyOf("rotten"), "r1tten", f.imported)
	if got := f.check(); got.Damaged != 2 || got.Repairable != 0 {
		t.Errorf("both copies damaged: %+v", got)
	}
	// Read fine again: no longer a problem.
	f.write(f.library("rotten"), "rotten", f.imported)
	f.write(f.copyOf("rotten"), "rotten", f.imported)
	if got := f.check(); got.Damaged != 0 {
		t.Errorf("after restoring: %+v", got)
	}
}

func TestUnpluggedDriveIsNotMissingFiles(t *testing.T) {
	f := newFixture(t)
	f.add("a")
	if err := os.Rename(f.drive, f.drive+"-out"); err != nil {
		t.Fatal(err)
	}
	if got := f.check(); got.BackupMissing != 0 || got.BackupCheckedAt != "" || got.LibraryCheckedAt == "" {
		t.Errorf("drive unplugged before: %+v", got)
	}

	// Unplugged between listing the files and reading them.
	j := job{place: backup.DestDir(f.drive), path: f.copyOf("a")}
	if state, err := f.checkOne(j); err == nil {
		t.Errorf("an unplugged drive gave the result %q", state)
	}

	if err := os.Rename(f.drive+"-out", f.drive); err != nil {
		t.Fatal(err)
	}
	if got := f.check(); got.BackupCheckedAt == "" {
		t.Errorf("drive back: %+v", got)
	}
}

func TestUnaskedChecks(t *testing.T) {
	f := newFixture(t)
	f.add("a")
	power := false
	f.OnACPower = func() bool { return power }
	f.pass()
	if f.due(db.PlaceLibrary) != 1 {
		t.Error("ran on battery")
	}
	power = true
	f.pass()
	if f.due(db.PlaceLibrary) != 0 {
		t.Error("library not checked")
	}
	root := backup.DestDir(f.drive)
	if f.due(root) != 1 {
		t.Error("read a drive that was only just connected")
	}
	f.driveSince = time.Now().Add(-driveSettle)
	f.Stop()
	f.pass()
	if f.due(root) != 1 {
		t.Error("ran right after being stopped")
	}
	f.quietUntil = time.Time{}
	f.pass()
	if f.due(root) != 0 {
		t.Error("drive not checked after settling")
	}
	// Asked for: battery doesn't matter, and it is remembered in the catalog.
	power = false
	if got := f.check(); f.due(db.PlaceLibrary) != 0 || got.Running {
		t.Errorf("asked for on battery: %+v", got)
	}
	if err := f.Request(); err != nil || f.due(db.PlaceLibrary) != 1 {
		t.Errorf("a request must make every copy due (%v)", err)
	}
}

func TestGivesWayAndStops(t *testing.T) {
	f := newFixture(t)
	f.add("a")
	f.paused.Store(true)
	if err := f.Request(); err != ErrPaused {
		t.Errorf("Request while paused = %v", err)
	}
	f.paused.Store(false)

	for name, end := range map[string]func(){
		"stop":  f.Stop,
		"pause": func() { f.paused.Store(true) },
	} {
		f.paused.Store(false)
		var asks atomic.Int32
		f.Busy = func() bool { return asks.Add(1) > 1 } // a card arrives as the pass starts
		if err := f.Request(); err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() { f.pass(); close(done) }()
		time.Sleep(30 * time.Millisecond)
		if !f.Summary().Running {
			t.Errorf("%s: should be waiting for the pipeline", name)
		}
		end()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s did not end the check", name)
		}
		if f.Summary().Running || f.due(db.PlaceLibrary) != 1 {
			t.Errorf("%s: %+v, and the copy must still be due", name, f.Summary())
		}
	}
}

func TestDamagedOrEdited(t *testing.T) {
	f := newFixture(t)
	day := 24 * time.Hour
	checked := f.imported.Add(60 * day)
	for name, tc := range map[string]struct {
		last              string // state at checked, "" = never checked
		modified, changed time.Time
		backup            bool
		want              string
	}{
		"untouched, never checked":     {"", f.imported, f.imported, false, db.CopyDamaged},
		"saved, never checked":         {"", checked, checked, false, db.CopyChanged},
		"saved, old date kept":         {"", f.imported, checked, false, db.CopyChanged},
		"moved to a new Mac, then ok":  {db.CopyOK, f.imported, checked.Add(-day), false, db.CopyDamaged},
		"saved since it was ok":        {db.CopyOK, f.imported, checked.Add(day), false, db.CopyChanged},
		"still damaged":                {db.CopyDamaged, f.imported, checked.Add(-day), false, db.CopyDamaged},
		"still changed":                {db.CopyChanged, f.imported, checked.Add(-day), false, db.CopyChanged},
		"backup copied after a month":  {"", f.imported, f.imported.Add(30 * day), true, db.CopyDamaged},
		"someone saved to the backup":  {"", checked, checked, true, db.CopyChanged},
		"was missing, came back wrong": {db.CopyMissing, f.imported, f.imported, false, db.CopyDamaged},
	} {
		path := filepath.Join(t.TempDir(), "x")
		f.write(path, "x", tc.modified)
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		f.ChangeTime = func(os.FileInfo) time.Time { return tc.changed }
		j := job{place: db.PlaceLibrary}
		if tc.backup {
			j.place = backup.DestDir(f.drive)
		}
		j.ImportTimestamp = f.imported.UTC().Format(time.RFC3339)
		if tc.last != "" {
			j.LastState, j.LastCheckedAt = tc.last, checked.UTC().Format(time.RFC3339)
		}
		if got := f.wrongContents(j, fi); got != tc.want {
			t.Errorf("%s: got %s, want %s", name, got, tc.want)
		}
	}
}
