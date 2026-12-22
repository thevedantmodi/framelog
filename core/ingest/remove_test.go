package ingest

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/thevedantmodi/framelog/core/activity"
	"github.com/thevedantmodi/framelog/core/backup"
	"github.com/thevedantmodi/framelog/core/db"
)

// removalSetup is a library with a mounted backup drive. The fake trash moves
// files to a folder, but fails for names containing "stuck".
type removalSetup struct {
	p            *Pipeline
	drive, trash string
}

func newRemoval(t *testing.T) *removalSetup {
	t.Helper()
	p, _, _ := newPipeline(t, "exit 1")
	s := &removalSetup{p: p, drive: t.TempDir(), trash: t.TempDir()}
	p.BackupPath = s.drive
	p.TrashPath = writeFakeBin(t, t.TempDir(), "trash", fmt.Sprintf(`
rc=0
for f in "$@"; do
  case "$f" in *stuck*) echo "can't trash $f" >&2; rc=1 ;; *) mv "$f" %q || rc=1 ;; esac
done
exit $rc`, s.trash))
	return s
}

// add puts rel in the library and on the backup, and returns its library path.
func (s *removalSetup) add(t *testing.T, rel string, inCatalog bool) string {
	t.Helper()
	path := filepath.Join(s.p.OriginalsPath, rel)
	for _, f := range []string{path, filepath.Join(backup.DestDir(s.drive), rel)} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if inCatalog {
		model, lat := "ILCE-7CM2", 1.5
		if err := db.InsertPhoto(s.p.DB, db.Photo{Hash: rel, OriginalFilename: "DSC.ARW", ImportedPath: path,
			CameraModel: &model, CaptureDate: testDate, ImportTimestamp: "2026-06-22T12:00:00Z",
			GPSLat: &lat, Status: db.StatusPublished, QuickHash: "q" + rel}); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func (s *removalSetup) count(t *testing.T) int {
	t.Helper()
	n, err := db.PhotoCount(s.p.DB)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func wantFiles(t *testing.T, present bool, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if exists(p) != present {
			t.Errorf("%s: present = %v, want %v", p, !present, present)
		}
	}
}

func TestRemovePhotos_LibraryAndBackup(t *testing.T) {
	s := newRemoval(t)
	const day = "2026/05/13/"
	raw := s.add(t, day+"a.cr3", true)
	xmp := s.add(t, day+"a.xmp", false)
	orphan := s.add(t, day+"b.cr3", false) // on disk only, like photos dropped from the catalog
	other := s.add(t, "2026/05/14/c.arw", true)
	notes := s.add(t, day+"notes.txt", false)
	folder := filepath.Dir(raw)

	dry, err := s.p.RemovePhotos(Removal{Paths: []string{folder, raw}, DryRun: true})
	want := RemovalResult{Photos: 2, Bytes: 10, FileTypes: "CR3 2", OnBackup: 2}
	if err != nil || dry != want {
		t.Fatalf("dry run = %+v, %v; want %+v", dry, err, want)
	}
	wantFiles(t, true, raw, xmp, orphan)

	got, err := s.p.RemovePhotos(Removal{Paths: []string{folder}, FromBackup: true, Expected: 2})
	want.Removed = 2
	if err != nil || got != want {
		t.Fatalf("removal = %+v, %v; want %+v", got, err, want)
	}
	onDrive := filepath.Join(backup.DestDir(s.drive), day)
	wantFiles(t, false, raw, xmp, orphan, filepath.Join(onDrive, "a.cr3"), filepath.Join(onDrive, "a.xmp"))
	wantFiles(t, true, other, notes, filepath.Join(onDrive, "notes.txt"), filepath.Join(s.trash, "a.cr3"))
	if n := s.count(t); n != 1 {
		t.Errorf("catalog lists %d photos, want 1", n)
	}
}

func TestRemovePhotos_KeepsBackupUnlessAsked(t *testing.T) {
	s := newRemoval(t)
	raw := s.add(t, "2026/05/13/a.cr3", true)
	if r, err := s.p.RemovePhotos(Removal{Paths: []string{raw}, Expected: 1}); err != nil || r.Removed != 1 {
		t.Fatalf("removal = %+v, %v", r, err)
	}
	wantFiles(t, false, raw)
	wantFiles(t, true, filepath.Join(backup.DestDir(s.drive), "2026/05/13/a.cr3"))
}

// What can't go to the Trash stays, with exactly the catalog row it had.
func TestRemovePhotos_FailureKeepsPhotoAndRow(t *testing.T) {
	s := newRemoval(t)
	ok := s.add(t, "2026/05/13/a.cr3", true)
	stuck := s.add(t, "2026/05/13/stuck.cr3", true)
	r, err := s.p.RemovePhotos(Removal{Paths: []string{filepath.Dir(ok)}, Expected: 2})
	if err != nil || r.Removed != 1 || r.Failed != 1 {
		t.Fatalf("removal = %+v, %v; want 1 removed, 1 failed", r, err)
	}
	wantFiles(t, true, stuck)
	rows, err := db.TakePhotos(s.p.DB, []string{stuck})
	model, lat := "ILCE-7CM2", 1.5
	want := []db.Photo{{Hash: "2026/05/13/stuck.cr3", OriginalFilename: "DSC.ARW", ImportedPath: stuck,
		CameraModel: &model, CaptureDate: testDate, ImportTimestamp: "2026-06-22T12:00:00Z",
		GPSLat: &lat, Status: db.StatusPublished, QuickHash: "q2026/05/13/stuck.cr3"}}
	if err != nil || !reflect.DeepEqual(rows, want) {
		t.Errorf("row = %+v, %v; want %+v", rows, err, want)
	}
}

// A backup copy that won't go keeps its library photo too, so both are still
// there to try again.
func TestRemovePhotos_BackupFailureKeepsLibraryPhoto(t *testing.T) {
	s := newRemoval(t)
	raw := s.add(t, "2026/05/13/stuck.cr3", true)
	r, err := s.p.RemovePhotos(Removal{Paths: []string{raw}, FromBackup: true, Expected: 1})
	if err != nil || r.Removed != 0 || r.Failed != 1 {
		t.Fatalf("removal = %+v, %v; want 1 failed", r, err)
	}
	wantFiles(t, true, raw)
	if n := s.count(t); n != 1 {
		t.Errorf("catalog lists %d photos, want 1", n)
	}
}

// Files on an unplugged drive look gone. They must not count as removed.
func TestRemovePhotos_DriveUnpluggedMidway(t *testing.T) {
	s := newRemoval(t)
	raw := s.add(t, "2026/05/13/a.cr3", true)
	s.p.TrashPath = writeFakeBin(t, t.TempDir(), "trash", fmt.Sprintf("mv %q %q", s.drive, s.drive+"-away"))
	r, err := s.p.RemovePhotos(Removal{Paths: []string{raw}, FromBackup: true, Expected: 1})
	if err != nil || r.Removed != 0 || r.Failed != 1 {
		t.Fatalf("removal = %+v, %v; want 1 failed", r, err)
	}
	wantFiles(t, true, raw)
	if n := s.count(t); n != 1 {
		t.Errorf("catalog lists %d photos, want 1", n)
	}
}

func TestRemovePhotos_Refusals(t *testing.T) {
	s := newRemoval(t)
	raw := s.add(t, "2026/05/13/a.cr3", true)
	outside := filepath.Join(t.TempDir(), "x.arw")
	if err := os.WriteFile(outside, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(filepath.Dir(raw), "link.arw")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		req  Removal
		prep func()
		want error
	}{
		"outside":       {req: Removal{Paths: []string{outside}, Expected: 1}, want: ErrOutsideLibrary},
		"dot-dot":       {req: Removal{Paths: []string{s.p.OriginalsPath + "/.."}, Expected: 1}, want: ErrOutsideLibrary},
		"relative":      {req: Removal{Paths: []string{"a.cr3"}, Expected: 1}, want: ErrOutsideLibrary},
		"link out":      {req: Removal{Paths: []string{link}, Expected: 1}, want: ErrOutsideLibrary},
		"everything":    {req: Removal{Paths: []string{s.p.OriginalsPath}, Expected: 1}, want: ErrWholeLibrary},
		"count changed": {req: Removal{Paths: []string{raw}, Expected: 2}, want: ErrSelectionChanged},
		"no count":      {req: Removal{Paths: []string{raw}}, want: ErrSelectionChanged},
		"file gone":     {req: Removal{Paths: []string{raw + "x"}, Expected: 1}, want: ErrSelectionChanged},
		"no drive": {req: Removal{Paths: []string{raw}, FromBackup: true, Expected: 1},
			prep: func() { s.p.BackupPath = s.drive + "-away" }, want: ErrBackupNotMounted},
		"no trash": {req: Removal{Paths: []string{raw}, Expected: 1},
			prep: func() { s.p.TrashPath = "" }, want: ErrTrashUnavailable},
		"card busy": {req: Removal{Paths: []string{raw}, Expected: 1}, prep: func() {
			s.p.Activity = &activity.Tracker{}
			s.p.Activity.Start(activity.PhaseVerifying, "Untitled", 1)
		}, want: ErrIngestAlreadyRunning},
	} {
		t.Run(name, func(t *testing.T) {
			drive, trash := s.p.BackupPath, s.p.TrashPath
			defer func() { s.p.BackupPath, s.p.TrashPath, s.p.Activity = drive, trash, nil }()
			if tc.prep != nil {
				tc.prep()
			}
			if _, err := s.p.RemovePhotos(tc.req); !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
			wantFiles(t, true, raw, outside)
			if n := s.count(t); n != 1 {
				t.Errorf("catalog lists %d photos, want 1", n)
			}
		})
	}
	if s.p.IngestRunning() {
		t.Error("the running flag was left set")
	}
}

func TestRemovePhotos_SharedSidecarStays(t *testing.T) {
	s := newRemoval(t)
	raw := s.add(t, "2026/05/13/a.cr3", true)
	dng := s.add(t, "2026/05/13/a.dng", false)
	xmp := s.add(t, "2026/05/13/a.xmp", false)
	if r, err := s.p.RemovePhotos(Removal{Paths: []string{raw}, Expected: 1}); err != nil || r.Removed != 1 {
		t.Fatalf("removal = %+v, %v", r, err)
	}
	wantFiles(t, true, dng, xmp)
	if r, err := s.p.RemovePhotos(Removal{Paths: []string{dng}, Expected: 1}); err != nil || r.Removed != 1 {
		t.Fatalf("removal = %+v, %v", r, err)
	}
	wantFiles(t, false, dng, xmp)
}

func TestRemovePhotos_MoreThanOneBatch(t *testing.T) {
	s := newRemoval(t)
	var paths []string
	n := removalBatch*2 + 1
	for i := range n {
		paths = append(paths, s.add(t, fmt.Sprintf("2026/05/13/%03d.cr3", i), true))
	}
	r, err := s.p.RemovePhotos(Removal{Paths: paths, FromBackup: true, Expected: n})
	if err != nil || r.Removed != n || r.Failed != 0 {
		t.Fatalf("removal = %+v, %v; want %d removed", r, err, n)
	}
	wantFiles(t, false, paths...)
	if left := s.count(t); left != 0 {
		t.Errorf("catalog lists %d photos, want 0", left)
	}
}

func TestFindTrash(t *testing.T) {
	old := trashCandidates
	defer func() { trashCandidates = old }()
	trashCandidates = nil
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if p, err := FindTrash(); err == nil {
		t.Errorf("found %s on an empty PATH", p)
	}
	want := writeFakeBin(t, dir, "trash", "exit 0")
	if p, err := FindTrash(); err != nil || !strings.HasSuffix(p, want) {
		t.Errorf("FindTrash = %q, %v; want %q", p, err, want)
	}
}
