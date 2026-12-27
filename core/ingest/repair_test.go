package ingest

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/thevedantmodi/framelog/core/backup"
	"github.com/thevedantmodi/framelog/core/db"
)

// damage adds a photo whose copy at one place is bad, and returns the paths of
// the bad copy and the good one.
func (s *removalSetup) damage(t *testing.T, rel string, inLibrary bool) (bad, good string) {
	t.Helper()
	lib := s.add(t, rel, false)
	content := "contents of " + rel
	sum := sha256.Sum256([]byte(content))
	hash := hex.EncodeToString(sum[:])
	if err := db.InsertPhoto(s.p.DB, db.Photo{Hash: hash, ImportedPath: lib, ImportTimestamp: "2026-06-22T12:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	root := backup.DestDir(s.drive)
	bad, good, place, other := lib, filepath.Join(root, rel), db.PlaceLibrary, root
	if !inLibrary {
		bad, good, place, other = good, bad, other, place
	}
	for path, body := range map[string]string{bad: "rot", good: content} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Date(2026, 6, 22, 12, 0, 0, 0, time.UTC)
	if err := os.Chtimes(good, old, old); err != nil {
		t.Fatal(err)
	}
	for p, state := range map[string]string{place: db.CopyDamaged, other: db.CopyOK} {
		if err := db.SetCopyState(s.p.DB, hash, p, state, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	return bad, good
}

func body(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRepairPhotos(t *testing.T) {
	s := newRemoval(t)
	a, goodA := s.damage(t, "2026/05/13/a.arw", true)
	b, _ := s.damage(t, "2026/05/13/b.arw", false)
	if _, err := s.p.RepairPhotos(1); !errors.Is(err, ErrSelectionChanged) {
		t.Fatalf("wrong count: %v", err)
	}
	r, err := s.p.RepairPhotos(2)
	if err != nil || r != (RepairResult{Repaired: 2}) {
		t.Fatalf("got %+v, %v", r, err)
	}
	if body(t, a) != "contents of 2026/05/13/a.arw" || body(t, b) != "contents of 2026/05/13/b.arw" {
		t.Error("the good contents did not replace the damaged ones")
	}
	if body(t, filepath.Join(s.trash, "a (damaged).arw")) != "rot" {
		t.Error("the damaged file should be in the Trash")
	}
	fa, _ := os.Stat(a)
	fg, _ := os.Stat(goodA)
	if !fa.ModTime().Equal(fg.ModTime()) {
		t.Error("different dates would make the next backup see a change")
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(a), ".*")); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
	if r, err := s.p.RepairPhotos(0); err != nil || r != (RepairResult{}) {
		t.Errorf("nothing should be left to repair: %+v, %v", r, err)
	}
}

func TestRepairPhotos_KeepsWhatItCannotReplace(t *testing.T) {
	s := newRemoval(t)
	stuck, _ := s.damage(t, "2026/05/13/stuck.arw", true) // can't go to the Trash
	bothBad, other := s.damage(t, "2026/05/13/both.arw", true)
	fine, _ := s.damage(t, "2026/05/13/fine.arw", true) // an out-of-date result
	if err := os.WriteFile(other, []byte("rot too"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fine, []byte("contents of 2026/05/13/fine.arw"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := s.p.RepairPhotos(3)
	if err != nil || r != (RepairResult{Repaired: 1, Failed: 2}) {
		t.Fatalf("got %+v, %v", r, err)
	}
	if body(t, stuck) != "rot" || body(t, bothBad) != "rot" || body(t, other) != "rot too" {
		t.Error("a file that can't be repaired must stay as it was")
	}
	entries, _ := os.ReadDir(filepath.Dir(stuck))
	if len(entries) != 3 {
		t.Errorf("library folder: %v", entries)
	}
	if trashed, _ := os.ReadDir(s.trash); len(trashed) != 0 {
		t.Errorf("in the Trash: %v", trashed)
	}
}

func TestRepairPhotos_Refusals(t *testing.T) {
	s := newRemoval(t)
	bad, _ := s.damage(t, "2026/05/13/a.arw", true)
	s.p.TryAcquire()
	if _, err := s.p.RepairPhotos(1); !errors.Is(err, ErrIngestAlreadyRunning) {
		t.Errorf("busy: %v", err)
	}
	s.p.Release()
	trash := s.p.TrashPath
	s.p.TrashPath = ""
	if _, err := s.p.RepairPhotos(1); !errors.Is(err, ErrTrashUnavailable) {
		t.Errorf("no trash: %v", err)
	}
	s.p.TrashPath = trash
	os.RemoveAll(s.drive)
	if _, err := s.p.RepairPhotos(1); !errors.Is(err, ErrBackupNotMounted) {
		t.Errorf("unplugged: %v", err)
	}
	if body(t, bad) != "rot" {
		t.Error("a refusal must change nothing")
	}
}
