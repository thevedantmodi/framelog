package ingest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/thevedantmodi/framelog/core/backup"
	"github.com/thevedantmodi/framelog/core/db"
)

func catalogSnapshots(t *testing.T, drive string) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(backup.CatalogDir(drive), "catalog-*.db"))
	if err != nil {
		t.Fatal(err)
	}
	return paths
}

func TestCatalogSnapshot_AfterImportAndBackupNow(t *testing.T) {
	p, inbox, _ := newPipeline(t, fakeExiftoolScript(testModel, testDate, testLat, testLon))
	p.RclonePath = writeFakeBin(t, t.TempDir(), "rclone", "exit 0")
	p.BackupPath = t.TempDir()

	writePhoto(t, inbox, "photo.raf")
	if _, err := p.RunIngest(); err != nil {
		t.Fatal(err)
	}
	snaps := catalogSnapshots(t, p.BackupPath)
	if len(snaps) != 1 {
		t.Fatalf("after import: snapshots = %v, want 1", snaps)
	}
	if n, err := db.SnapshotPhotoCount(snaps[0]); err != nil || n != 1 {
		t.Errorf("snapshot has %d photos, %v; want 1", n, err)
	}

	// backup_now to a new drive.
	p.SetBackupPath(t.TempDir())
	if _, err := p.RunBackup(); err != nil {
		t.Fatal(err)
	}
	if snaps := catalogSnapshots(t, p.getBackupPath()); len(snaps) != 1 {
		t.Errorf("after backup_now: snapshots = %v, want 1", snaps)
	}
}

// One photo that never copies must not leave the catalog without a backup,
// and the photo failure must still be reported as one.
func TestCatalogSnapshot_AlsoAfterPartialPhotoFailure(t *testing.T) {
	p, _, _ := newPipeline(t, fakeExiftoolScript(testModel, testDate, testLat, testLon))
	p.RclonePath = fakeFailingRclone(t, t.TempDir(), filepath.Join(t.TempDir(), "calls"))
	p.BackupPath = t.TempDir()
	run, err := p.RunBackup()
	if err != nil || run.Outcome != db.BackupFailed {
		t.Fatalf("run = %+v, %v", run, err)
	}
	if snaps := catalogSnapshots(t, p.BackupPath); len(snaps) != 1 {
		t.Errorf("snapshots = %v, want 1", snaps)
	}
}

func TestCatalogSnapshot_FailureLeavesPhotoBackupOK(t *testing.T) {
	p, inbox, logPath := newPipeline(t, fakeExiftoolScript(testModel, testDate, testLat, testLon))
	counter := filepath.Join(t.TempDir(), "calls")
	p.RclonePath = writeFakeBin(t, t.TempDir(), "rclone", "echo x >> "+counter)
	p.BackupPath = t.TempDir()
	// A file where the snapshot folder belongs makes every snapshot fail.
	if err := os.WriteFile(backup.CatalogDir(p.BackupPath), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	writePhoto(t, inbox, "photo.raf")
	if _, err := p.RunIngest(); err != nil {
		t.Fatal(err)
	}
	last, err := db.LastBackupRun(p.DB)
	if err != nil || last == nil || last.Outcome != db.BackupOK || last.Error != "" {
		t.Errorf("last run = %+v, %v; want ok", last, err)
	}
	if p.BackupPending() {
		t.Error("a failed catalog snapshot must not make the backup pending")
	}
	const want = "It couldn't be saved to the backup drive"
	if msg, err := db.LastCatalogError(p.DB, p.BackupPath); err != nil || msg != want {
		t.Errorf("LastCatalogError = %q, %v; want %q", msg, err, want)
	}
	if log := strings.Join(readLines(t, logPath), "\n"); !strings.Contains(log, "[BACKUP] WARN catalog snapshot failed") {
		t.Errorf("failure not logged:\n%s", log)
	}
	if _, err := p.RunIngest(); err != nil {
		t.Fatal(err)
	}
	if n := countLines(t, counter); n != 1 {
		t.Errorf("rclone calls = %d, want 1 (no retry loop)", n)
	}

	// backup_now reports it, unplugging the drive doesn't hide it, and the
	// next snapshot that works clears it.
	if run, err := p.RunBackup(); err != nil || run.Outcome != db.BackupOK || run.CatalogError != want {
		t.Errorf("RunBackup = %+v, %v; want ok with a catalog error", run, err)
	}
	drive := p.BackupPath
	if err := os.Rename(drive, drive+"-away"); err != nil {
		t.Fatal(err)
	}
	if run, err := p.RunBackup(); err != nil || run.Outcome != db.BackupDriveMissing {
		t.Fatalf("RunBackup = %+v, %v; want drive_missing", run, err)
	}
	if msg, _ := db.LastCatalogError(p.DB, drive); msg != want {
		t.Errorf("after unplugging: %q, want the warning kept", msg)
	}
	if err := os.Rename(drive+"-away", drive); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(backup.CatalogDir(drive)); err != nil {
		t.Fatal(err)
	}
	if run, err := p.RunBackup(); err != nil || run.CatalogError != "" {
		t.Errorf("RunBackup = %+v, %v; want no catalog error", run, err)
	}
	if msg, _ := db.LastCatalogError(p.DB, drive); msg != "" {
		t.Errorf("after a good snapshot: %q, want no warning", msg)
	}
}

func TestExplainCatalogError(t *testing.T) {
	wrap := func(err error) error { return &os.PathError{Op: "write", Path: "/Volumes/Nate/x", Err: err} }
	for _, tc := range []struct {
		err     error
		mounted bool
		want    string
	}{
		{wrap(syscall.ENOSPC), true, "Backup drive is full"},
		{wrap(syscall.EACCES), true, "Backup drive doesn't allow writing"},
		{wrap(syscall.EROFS), true, "Backup drive doesn't allow writing"},
		{wrap(syscall.EIO), false, "Backup drive was disconnected"},
		{wrap(syscall.EIO), true, "It couldn't be saved to the backup drive"},
		// This Mac's disk being full must not be blamed on the drive.
		{fmt.Errorf("%w: %w", backup.ErrCatalogUnreadable, wrap(syscall.ENOSPC)), true,
			"The catalog on this Mac couldn't be copied"},
	} {
		if got := explainCatalogError(tc.err, tc.mounted); got != tc.want {
			t.Errorf("explainCatalogError(%v, %v) = %q, want %q", tc.err, tc.mounted, got, tc.want)
		}
	}
}

func TestCatalogSnapshot_DriveMissingIsNotTried(t *testing.T) {
	p, _, logPath := newPipeline(t, fakeExiftoolScript(testModel, testDate, testLat, testLon))
	p.RclonePath = writeFakeBin(t, t.TempDir(), "rclone", "exit 0")
	p.BackupPath = filepath.Join(t.TempDir(), "unplugged")
	if run, err := p.RunBackup(); err != nil || run.Outcome != db.BackupDriveMissing {
		t.Fatalf("run = %+v, %v", run, err)
	}
	if _, err := os.Stat(p.BackupPath); !os.IsNotExist(err) {
		t.Error("the missing drive's folder was created")
	}
	if log := strings.Join(readLines(t, logPath), "\n"); strings.Contains(log, "catalog") {
		t.Errorf("snapshot tried without a drive:\n%s", log)
	}
}
