package cardverify

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thevedantmodi/framelog/core/backup"
)

// check runs Verify with the given mode and card UUID and saves the report,
// so the next check can reuse it — the way the daemon does.
func (f *fixture) check(backupPath, uuid string, full bool) *Report {
	f.t.Helper()
	rep, err := Verify(Options{
		VolumePath:    f.card,
		VolumeUUID:    uuid,
		DB:            f.conn,
		OriginalsPath: f.originals,
		BackupPath:    backupPath,
		SessionStart:  time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC),
		Full:          full,
	})
	if err != nil {
		f.t.Fatalf("Verify: %v", err)
	}
	if _, err := Save(f.conn, rep, filepath.Join(f.t.TempDir(), "reports")); err != nil {
		f.t.Fatalf("Save: %v", err)
	}
	return rep
}

func newIncrementalFixture(t *testing.T) *fixture {
	f := newFixture(t)
	f.quickHashes = true
	return f
}

// settle makes the last saved check look as if it started a little after
// every file the test has written so far — in real use files are written
// seconds to days before the check, never in the same second.
func (f *fixture) settle() {
	f.t.Helper()
	at := time.Now().Add(3 * time.Second).UTC().Format(time.RFC3339)
	if _, err := f.conn.Exec("UPDATE card_reports SET started_at = ? WHERE id = (SELECT MAX(id) FROM card_reports)", at); err != nil {
		f.t.Fatal(err)
	}
}

func reused(r *Report, rel string) bool {
	for _, f := range r.Files {
		if f.RelPath == filepath.FromSlash(rel) {
			return f.Reused
		}
	}
	return false
}

func TestIncremental_FirstCheckReadsEverything(t *testing.T) {
	f := newIncrementalFixture(t)
	f.healthyCard()
	r := f.check(f.backup, "UUID-1", false)
	if !r.SafeToFormat || r.FilesReused != 0 {
		t.Fatalf("safe=%v reused=%d", r.SafeToFormat, r.FilesReused)
	}
	if r.BytesRead != r.BytesFull || r.BytesRead == 0 {
		t.Fatalf("first check should read everything: read %d of %d", r.BytesRead, r.BytesFull)
	}
}

func TestIncremental_SecondCheckReadsOnlyNewFiles(t *testing.T) {
	f := newIncrementalFixture(t)
	f.healthyCard()
	f.check(f.backup, "UUID-1", false)
	f.settle()

	// A new shot lands on the card and is imported.
	f.imported("DCIM/100MSDCF/DSC00005.ARW", "raw-5-new", "2026/11/08/e_55555555.arw", "2026-11-08T10:00:00Z")
	r := f.check(f.backup, "UUID-1", false)

	if !r.SafeToFormat {
		t.Fatalf("not safe: %v", r.Problems)
	}
	if r.FilesReused != 4 || reused(r, "DCIM/100MSDCF/DSC00005.ARW") {
		t.Fatalf("reused=%d, new file reused=%v", r.FilesReused, reused(r, "DCIM/100MSDCF/DSC00005.ARW"))
	}
	// Only the new file is read: card + library + backup copies.
	if want := int64(3 * len("raw-5-new")); r.BytesRead != want {
		t.Fatalf("BytesRead = %d, want %d (only the new file, three times)", r.BytesRead, want)
	}
	if !strings.Contains(r.ReadSummary(), "4 files unchanged") {
		t.Errorf("ReadSummary = %q", r.ReadSummary())
	}
	if !strings.Contains(strings.Join(r.Notes, "\n"), "confirmed by size and fingerprint") {
		t.Errorf("notes missing reuse line: %v", r.Notes)
	}
	if rec := RenderReceipt(r); !strings.Contains(rec, "5/5 verified (1 re-read with SHA-256 now; 4 unchanged") {
		t.Errorf("receipt library line wrong:\n%s", rec)
	}
	if got := r.Summary().FilesReused; got != 4 {
		t.Errorf("DB report FilesReused = %d, want 4", got)
	}
}

func TestIncremental_FullCheckRereadsEverything(t *testing.T) {
	f := newIncrementalFixture(t)
	f.healthyCard()
	f.check(f.backup, "UUID-1", false)
	f.settle()
	r := f.check(f.backup, "UUID-1", true)
	if r.FilesReused != 0 || r.BytesRead != r.BytesFull {
		t.Fatalf("full check reused=%d read %d of %d", r.FilesReused, r.BytesRead, r.BytesFull)
	}
	if !strings.HasPrefix(r.ReadSummary(), "full check: read") {
		t.Errorf("ReadSummary = %q", r.ReadSummary())
	}
}

func TestIncremental_OtherCardReusesNothing(t *testing.T) {
	f := newIncrementalFixture(t)
	f.healthyCard()
	f.check(f.backup, "UUID-1", false)
	f.settle()
	if r := f.check(f.backup, "UUID-2", false); r.FilesReused != 0 {
		t.Fatalf("different card reused %d files", r.FilesReused)
	}
	if r := f.check(f.backup, "", false); r.FilesReused != 0 {
		t.Fatalf("unidentified card reused %d files", r.FilesReused)
	}
}

func TestIncremental_ChangedCardFileIsReread(t *testing.T) {
	f := newIncrementalFixture(t)
	f.healthyCard()
	f.check(f.backup, "UUID-1", false)
	f.settle()
	// Same path and size, different bytes (e.g. card reformatted and a new
	// photo reused the file name).
	f.onCard("DCIM/100MSDCF/DSC00001.ARW", "raw-9")
	r := f.check(f.backup, "UUID-1", false)
	if reused(r, "DCIM/100MSDCF/DSC00001.ARW") {
		t.Fatal("changed file was trusted")
	}
	if got := stateOf(t, r, "DCIM/100MSDCF/DSC00001.ARW"); got != StateNotInLibrary {
		t.Fatalf("state = %s, want not_in_library", got)
	}
	if r.SafeToFormat {
		t.Fatal("changed, unimported file must block")
	}
}

func TestIncremental_SizeCheckCatchesTruncatedAndMissingCopies(t *testing.T) {
	f := newIncrementalFixture(t)
	f.healthyCard()
	f.check(f.backup, "UUID-1", false)
	f.settle()

	if err := os.WriteFile(filepath.Join(f.originals, "2026/11/06/a_11111111.arw"), []byte("raw"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(backup.DestDir(f.backup), "2026/11/06/a_22222222.jpg")); err != nil {
		t.Fatal(err)
	}
	r := f.check(f.backup, "UUID-1", false)
	if got := stateOf(t, r, "DCIM/100MSDCF/DSC00001.ARW"); got != StateLibraryMismatch {
		t.Errorf("truncated library copy: state = %s", got)
	}
	if got := stateOf(t, r, "DCIM/100MSDCF/DSC00001.JPG"); got != StateBackupMissing {
		t.Errorf("deleted backup copy: state = %s", got)
	}
	if r.SafeToFormat {
		t.Fatal("must not be safe")
	}
	// And a file that failed last time is read in full next time.
	r2 := f.check(f.backup, "UUID-1", false)
	if reused(r2, "DCIM/100MSDCF/DSC00001.ARW") {
		t.Error("file whose last check failed was reused")
	}
}

// An app editing a library copy after the check — even same-size, even
// when it restores the old modification time — is caught: the copy's
// status-change time moves, so it is re-hashed instead of size-checked.
func TestIncremental_CopyEditedAfterCheckIsRehashed(t *testing.T) {
	f := newIncrementalFixture(t)
	f.healthyCard()
	f.check(f.backup, "UUID-1", false)
	at := time.Now().Add(1 * time.Second)
	if _, err := f.conn.Exec("UPDATE card_reports SET started_at = ?", at.UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Until(at) + 1100*time.Millisecond) // edits now land after the check

	lib := filepath.Join(f.originals, "2026/11/06/a_11111111.arw")
	old, err := os.Stat(lib)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lib, []byte("rXw-1"), 0o644); err != nil { // same size
		t.Fatal(err)
	}
	if err := os.Chtimes(lib, old.ModTime(), old.ModTime()); err != nil { // hide the mtime
		t.Fatal(err)
	}
	r := f.check(f.backup, "UUID-1", false)
	if got := stateOf(t, r, "DCIM/100MSDCF/DSC00001.ARW"); got != StateLibraryMismatch {
		t.Fatalf("state = %s, want library_mismatch", got)
	}
	if !reused(r, "DCIM/100MSDCF/DSC00001.JPG") {
		t.Error("untouched files should still be reused")
	}
}

// A backup that wasn't proven last time (drive unplugged, or no backup set
// up) is hashed in full even though the card side is reused.
func TestIncremental_UnprovenBackupIsHashed(t *testing.T) {
	f := newIncrementalFixture(t)
	f.healthyCard()
	f.check("", "UUID-1", false) // library-only check
	f.settle()
	r := f.check(f.backup, "UUID-1", false)
	if r.FilesReused != 4 || !r.SafeToFormat {
		t.Fatalf("reused=%d safe=%v %v", r.FilesReused, r.SafeToFormat, r.Problems)
	}
	var backupBytes int64
	for _, x := range r.Files {
		if x.Kind == KindMedia {
			backupBytes += x.Size
		}
	}
	if r.BytesRead != backupBytes {
		t.Fatalf("BytesRead = %d, want %d (backup copies only)", r.BytesRead, backupBytes)
	}
}

// Rows written before quick hashes existed can't be matched — read in full.
func TestIncremental_NoQuickHashMeansFullRead(t *testing.T) {
	f := newIncrementalFixture(t)
	f.healthyCard()
	f.check(f.backup, "UUID-1", false)
	f.settle()
	if _, err := f.conn.Exec("UPDATE photos SET quick_hash = NULL"); err != nil {
		t.Fatal(err)
	}
	if r := f.check(f.backup, "UUID-1", false); r.FilesReused != 0 {
		t.Fatalf("reused %d files without quick hashes", r.FilesReused)
	}
}
