package backup

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/thevedantmodi/framelog/core/db"
)

var snapTime = time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)

// openCatalog creates a live WAL catalog that stays open, like the daemon's,
// with automatic checkpoints off so new rows exist only in catalog.db-wal.
func openCatalog(t *testing.T) (*sql.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "catalog.db")
	conn, err := db.Open(path, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := db.InitDB(conn); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec("PRAGMA wal_checkpoint(TRUNCATE); PRAGMA wal_autocheckpoint=0"); err != nil {
		t.Fatal(err)
	}
	return conn, path
}

func addPhotos(t *testing.T, conn *sql.DB, prefix string, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if err := db.InsertPhoto(conn, db.Photo{Hash: fmt.Sprintf("%s-%d", prefix, i)}); err != nil {
			t.Fatal(err)
		}
	}
}

func snapshot(t *testing.T, catalog, drive string, at time.Time) CatalogResult {
	t.Helper()
	res, err := SnapshotCatalog(catalog, drive, at)
	if err != nil {
		t.Fatalf("SnapshotCatalog: %v", err)
	}
	if res.PruneErr != nil {
		t.Fatalf("PruneErr: %v", res.PruneErr)
	}
	return res
}

func filesIn(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func wantPhotos(t *testing.T, path string, want int) {
	t.Helper()
	if err := db.CheckIntegrity(path); err != nil {
		t.Errorf("%s: %v", filepath.Base(path), err)
	}
	if n, err := db.SnapshotPhotoCount(path); err != nil || n != want {
		t.Errorf("%s: %d photos, %v; want %d", filepath.Base(path), n, err, want)
	}
}

func TestSnapshotCatalog_IncludesWALContent(t *testing.T) {
	conn, catalog := openCatalog(t)
	addPhotos(t, conn, "wal", 50)

	// Prove the setup: the main file alone does not have these rows.
	raw, err := os.ReadFile(catalog)
	if err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(t.TempDir(), "plain.db")
	if err := os.WriteFile(plain, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	wantPhotos(t, plain, 0)

	// A drive name with characters that are special in SQLite URIs.
	drive := filepath.Join(t.TempDir(), "Photos 100%? #1")
	if err := os.Mkdir(drive, 0o755); err != nil {
		t.Fatal(err)
	}
	res := snapshot(t, catalog, drive, snapTime)
	if want := filepath.Join(drive, "catalog", "catalog-20261221T090000Z.db"); res.Path != want {
		t.Errorf("Path = %q, want %q", res.Path, want)
	}
	wantPhotos(t, res.Path, 50)
	// Only the snapshot: no .partial, -wal, -shm or -journal beside it.
	if got := filesIn(t, CatalogDir(drive)); len(got) != 1 {
		t.Errorf("files on drive = %v, want just the snapshot", got)
	}

	// It restores as a normal read-write catalog.
	restored := filepath.Join(t.TempDir(), "catalog.db")
	if err := copyAndSync(res.Path, restored); err != nil {
		t.Fatal(err)
	}
	back, err := db.Open(restored, false)
	if err != nil {
		t.Fatal(err)
	}
	defer back.Close()
	if err := db.InitDB(back); err != nil {
		t.Fatal(err)
	}
	addPhotos(t, back, "after-restore", 1)
	if n, err := db.PhotoCount(back); err != nil || n != 51 {
		t.Errorf("restored catalog has %d photos, %v; want 51", n, err)
	}
}

// A snapshot must not wait for the daemon's only connection, or `status`
// would wait for the snapshot in turn.
func TestSnapshotCatalog_DoesNotNeedTheDaemonsConnection(t *testing.T) {
	conn, catalog := openCatalog(t)
	addPhotos(t, conn, "committed", 3)
	tx, err := conn.Begin() // holds the pool's single connection
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback() //nolint:errcheck
	if _, err := tx.Exec("INSERT INTO photos (hash) VALUES ('uncommitted')"); err != nil {
		t.Fatal(err)
	}
	wantPhotos(t, snapshot(t, catalog, t.TempDir(), snapTime).Path, 3)
}

func TestSnapshotCatalog_SkipsWhenNothingChanged(t *testing.T) {
	conn, catalog := openCatalog(t)
	drive := t.TempDir()
	addPhotos(t, conn, "a", 2)
	first := snapshot(t, catalog, drive, snapTime)

	// Every backup records itself; that alone is not a change worth keeping.
	if err := db.InsertBackupRun(conn, db.BackupRun{Outcome: db.BackupOK}); err != nil {
		t.Fatal(err)
	}
	if res := snapshot(t, catalog, drive, snapTime.Add(time.Hour)); !res.Unchanged || res.Path != first.Path {
		t.Errorf("unchanged catalog: %+v", res)
	}
	// An edit that leaves the row count alone is a change.
	if _, err := conn.Exec("UPDATE photos SET status = 'published' WHERE hash = 'a-0'"); err != nil {
		t.Fatal(err)
	}
	second := snapshot(t, catalog, drive, snapTime.Add(2*time.Hour))
	if second.Unchanged {
		t.Error("status change not noticed")
	}
	// A damaged newest snapshot is never a reason to skip.
	if err := os.WriteFile(second.Path, []byte("not a database"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := snapshot(t, catalog, drive, snapTime.Add(3*time.Hour)); res.Unchanged {
		t.Error("skipped because of a damaged snapshot")
	}
}

func TestSnapshotCatalog_SameSecondNeverOverwrites(t *testing.T) {
	conn, catalog := openCatalog(t)
	drive := t.TempDir()
	addPhotos(t, conn, "a", 1)
	first := snapshot(t, catalog, drive, snapTime)
	addPhotos(t, conn, "b", 1)
	second := snapshot(t, catalog, drive, snapTime)
	wantPhotos(t, first.Path, 1)
	wantPhotos(t, second.Path, 2)
}

func TestSnapshotCatalog_InterruptedWritesKeepEarlierSnapshots(t *testing.T) {
	half := func(src, dst string) error {
		b, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, b[:len(b)/2], 0o644)
	}
	for name, broken := range map[string]func(src, dst string) error{
		"write error":        func(src, dst string) error { half(src, dst); return errors.New("device not configured") }, //nolint:errcheck
		"silently truncated": half,
		"drive pulled out":   func(_, dst string) error { return os.RemoveAll(filepath.Dir(filepath.Dir(dst))) },
	} {
		t.Run(name, func(t *testing.T) {
			conn, catalog := openCatalog(t)
			drive := filepath.Join(t.TempDir(), "drive")
			if err := os.Mkdir(drive, 0o755); err != nil {
				t.Fatal(err)
			}
			addPhotos(t, conn, "a", 1)
			first := snapshot(t, catalog, drive, snapTime)
			before := filesIn(t, CatalogDir(drive))

			addPhotos(t, conn, "b", 1)
			copyToDrive = broken
			t.Cleanup(func() { copyToDrive = copyAndSync })
			if res, err := SnapshotCatalog(catalog, drive, snapTime.Add(time.Hour)); err == nil {
				t.Fatalf("no error; result %+v", res)
			}
			if name == "drive pulled out" {
				if _, err := os.Stat(drive); !os.IsNotExist(err) {
					t.Error("the missing drive's folder was recreated")
				}
				return
			}
			if got := filesIn(t, CatalogDir(drive)); !reflect.DeepEqual(got, before) {
				t.Errorf("files = %v, want %v", got, before)
			}
			wantPhotos(t, first.Path, 1)
		})
	}
}

// A crash or power cut can leave the temporary file; the next run replaces it.
func TestSnapshotCatalog_ReplacesLeftoverPartial(t *testing.T) {
	conn, catalog := openCatalog(t)
	drive := t.TempDir()
	addPhotos(t, conn, "a", 1)
	if err := os.Mkdir(CatalogDir(drive), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(CatalogDir(drive), catalogPartialName), []byte("half"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := snapshot(t, catalog, drive, snapTime)
	if got := filesIn(t, CatalogDir(drive)); !reflect.DeepEqual(got, []string{filepath.Base(res.Path)}) {
		t.Errorf("files = %v", got)
	}
}

func TestSnapshotCatalog_DamagedCatalogIsNotSaved(t *testing.T) {
	drive := t.TempDir()
	bad := filepath.Join(t.TempDir(), "catalog.db")
	if err := os.WriteFile(bad, []byte(strings.Repeat("garbage ", 1000)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := SnapshotCatalog(bad, drive, snapTime); err == nil {
		t.Error("want an error for a damaged catalog")
	}
	if got := filesIn(t, drive); len(got) != 0 {
		t.Errorf("drive touched: %v", got)
	}
}

func TestSnapshotCatalog_DriveMissing(t *testing.T) {
	_, catalog := openCatalog(t)
	drive := filepath.Join(t.TempDir(), "unplugged")
	if _, err := SnapshotCatalog(catalog, drive, snapTime); err == nil {
		t.Error("want an error when the drive is missing")
	}
	if _, err := os.Stat(drive); !os.IsNotExist(err) {
		t.Error("the missing drive's folder was created")
	}
}

func TestSnapshotCatalog_PrunesOnlyItsOwnFiles(t *testing.T) {
	conn, catalog := openCatalog(t)
	drive := t.TempDir()
	dir := CatalogDir(drive)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	unrelated := []string{
		"._catalog-20200101T000000Z.db", // left by macOS on exFAT
		"catalog-20200101T000000Z copy.db",
		"catalog-20200101T000000Z.db.bak",
		"catalog-2020.db",
		"catalog.db",
		"notes.txt",
	}
	for _, name := range unrelated {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("mine"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Even a folder whose name matches is left alone.
	folder := "catalog-20200102T000000Z.db"
	if err := os.Mkdir(filepath.Join(dir, folder), 0o755); err != nil {
		t.Fatal(err)
	}

	const runs = MaxCatalogSnapshots + 3
	var saved []string
	for i := 0; i < runs; i++ {
		addPhotos(t, conn, fmt.Sprint("run", i), 1)
		saved = append(saved, filepath.Base(snapshot(t, catalog, drive, snapTime.Add(time.Duration(i)*time.Hour)).Path))
	}

	got, err := listCatalogSnapshots(dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := saved[runs-MaxCatalogSnapshots:]; !reflect.DeepEqual(got, want) {
		t.Errorf("kept %v, want the newest %v", got, want)
	}
	for _, name := range append(unrelated, folder) {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("unrelated %q was deleted", name)
		}
	}
}

// The catalog is emptied, and many imports follow. The last snapshot from
// before must outlive them all, while the total stays bounded.
func TestSnapshotCatalog_EmptiedCatalogNeverPushesOutFullerSnapshots(t *testing.T) {
	conn, catalog := openCatalog(t)
	drive := t.TempDir()
	addPhotos(t, conn, "good", 100)
	good := snapshot(t, catalog, drive, snapTime)
	if _, err := conn.Exec("DELETE FROM photos"); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2*MaxCatalogSnapshots; i++ {
		addPhotos(t, conn, fmt.Sprint("new", i), 1)
		snapshot(t, catalog, drive, snapTime.Add(time.Duration(i)*time.Hour))
	}
	wantPhotos(t, good.Path, 100)
	if got := filesIn(t, CatalogDir(drive)); len(got) != MaxCatalogSnapshots+1 {
		t.Errorf("%d snapshots, want %d", len(got), MaxCatalogSnapshots+1)
	}
}

// With the clock set back, the new snapshot's name sorts oldest. It must
// still not be the one that is deleted.
func TestSnapshotCatalog_ClockSetBackKeepsNewSnapshot(t *testing.T) {
	conn, catalog := openCatalog(t)
	drive := t.TempDir()
	for i := 0; i < MaxCatalogSnapshots; i++ {
		addPhotos(t, conn, fmt.Sprint("run", i), 1)
		snapshot(t, catalog, drive, snapTime.Add(time.Duration(i)*time.Hour))
	}
	addPhotos(t, conn, "late", 1)
	res := snapshot(t, catalog, drive, snapTime.AddDate(-1, 0, 0))
	wantPhotos(t, res.Path, MaxCatalogSnapshots+1)
}
