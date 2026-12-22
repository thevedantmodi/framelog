package backup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thevedantmodi/framelog/core/config"
	"github.com/thevedantmodi/framelog/core/rclonerun"
)

// writeFakeBin creates dir/<name> as an executable shell script running body.
func writeFakeBin(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatalf("writeFakeBin %s: %v", name, err)
	}
	return p
}

// TestSync_BackupPathMissing asserts Sync returns (false, nil) without ever
// invoking rclone when backupPath does not exist. An unplugged drive must not
// fail the ingest batch that triggered the call.
func TestSync_BackupPathMissing(t *testing.T) {
	binDir := t.TempDir()
	sentinel := filepath.Join(t.TempDir(), "rclone-called")

	// Fake rclone writes a sentinel file when invoked; if Sync short-circuits
	// before calling it, the file must remain absent.
	rclone := writeFakeBin(t, binDir, "rclone",
		"touch "+sentinel)

	synced, err := Sync(rclone, t.TempDir(), "/nonexistent/backup/drive/path")
	if err != nil {
		t.Fatalf("Sync returned error for missing path: %v", err)
	}
	if synced {
		t.Error("Sync returned synced=true for missing backupPath")
	}
	if _, statErr := os.Stat(sentinel); statErr == nil {
		t.Error("rclone was invoked despite backupPath not existing (Sync should short-circuit)")
	}
}

// TestSync_Success verifies the args Sync passes to rclone are exactly
// ["copy", originalsPath, backupPath+"/originals"].
func TestSync_Success(t *testing.T) {
	binDir := t.TempDir()
	originals := t.TempDir()
	backupPath := t.TempDir()
	argsFile := filepath.Join(t.TempDir(), "rclone-args")

	// Fake rclone records its arguments and exits 0.
	rclone := writeFakeBin(t, binDir, "rclone",
		`echo "$@" > `+argsFile)

	synced, err := Sync(rclone, originals, backupPath)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if !synced {
		t.Error("Sync returned synced=false for existing backupPath")
	}

	raw, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("rclone args file not written: %v", err)
	}
	got := strings.TrimSpace(string(raw))
	wantParts := []string{"copy", originals, filepath.Join(backupPath, "originals"),
		"--immutable", "--modify-window " + ModifyWindow,
		"--exclude " + config.PartialGlob, rclonerun.NoInplace}
	for _, part := range wantParts {
		if !strings.Contains(got, part) {
			t.Errorf("rclone args %q does not contain %q", got, part)
		}
	}
}

// TestSync_RcloneFailure asserts that a non-zero rclone exit returns
// synced=false and a non-nil error that includes the stderr text.
func TestSync_RcloneFailure(t *testing.T) {
	binDir := t.TempDir()
	backupPath := t.TempDir()

	rclone := writeFakeBin(t, binDir, "rclone",
		`echo "permission denied" >&2; exit 1`)

	synced, err := Sync(rclone, t.TempDir(), backupPath)
	if err == nil {
		t.Fatal("Sync returned nil error for failing rclone")
	}
	if synced {
		t.Error("Sync returned synced=true for failing rclone")
	}
	if !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("error %q does not contain stderr text \"permission denied\"", err.Error())
	}
}

// TestFindRclone_LookPathFallback forces the candidate-list check to fail and
// asserts FindRclone resolves via exec.LookPath when a fake rclone is on PATH.
func TestFindRclone_LookPathFallback(t *testing.T) {
	orig := rcloneCandidates
	rcloneCandidates = []string{"/nonexistent/rclone-a", "/nonexistent/rclone-b"}
	t.Cleanup(func() { rcloneCandidates = orig })

	binDir := t.TempDir()
	writeFakeBin(t, binDir, "rclone", `exit 0`)
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))

	p, err := FindRclone()
	if err != nil {
		t.Fatalf("FindRclone: %v", err)
	}
	if p == "" {
		t.Fatal("FindRclone returned empty path")
	}
}

func TestFindRclone_NotFound(t *testing.T) {
	orig := rcloneCandidates
	rcloneCandidates = []string{"/nonexistent/rclone-a"}
	t.Cleanup(func() { rcloneCandidates = orig })

	t.Setenv("PATH", t.TempDir())
	_, err := FindRclone()
	if err == nil {
		t.Fatal("FindRclone returned nil error when binary absent")
	}
}

// TestSyncDetailed_RealRcloneDates runs the installed rclone (skipped without
// one) against a backup whose dates were rounded the way exFAT rounds them:
// those files must match on date alone, while a same-size rewrite with a
// clearly different date must still be reported and never overwritten.
func TestSyncDetailed_RealRcloneDates(t *testing.T) {
	rclone, err := FindRclone()
	if err != nil {
		t.Skip("rclone not installed")
	}
	originals, backupPath := t.TempDir(), t.TempDir()
	dest := DestDir(backupPath)
	if err := os.MkdirAll(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	write := func(path, body string, mtime time.Time) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(originals, "rounded.arw"), "same", base.Add(8098509*time.Nanosecond))
	write(filepath.Join(dest, "rounded.arw"), "same", base)
	write(filepath.Join(originals, "edited.jpg"), "new!", base.Add(time.Hour))
	write(filepath.Join(dest, "edited.jpg"), "orig", base)

	res, _ := SyncDetailed(rclone, originals, backupPath, nil)
	if res == nil {
		t.Fatal("nil Result")
	}
	if n := res.TimestampOnly(); n != 0 {
		t.Errorf("TimestampOnly = %d, want 0: exFAT rounding must not force a re-read", n)
	}
	if kept := res.KeptObjects(); len(kept) != 1 || kept[0] != "edited.jpg" {
		t.Errorf("KeptObjects = %v, want [edited.jpg]", kept)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "edited.jpg")); string(got) != "orig" {
		t.Errorf("backup copy overwritten: %q", got)
	}
}
