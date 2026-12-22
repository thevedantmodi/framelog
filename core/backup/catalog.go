package backup

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/thevedantmodi/framelog/core/db"
	"github.com/thevedantmodi/framelog/core/hasher"
)

// MaxCatalogSnapshots is how many dated catalog snapshots stay on the backup
// drive. SnapshotCatalog may keep more, but only ones that list more photos
// than the newest does.
const MaxCatalogSnapshots = 10

const (
	catalogTimeLayout = "20060102T150405Z" // UTC; no colons, which exFAT forbids
	// catalogPartialName is where a snapshot is written before it is known
	// to be good. One fixed name, so interrupted runs never pile up.
	catalogPartialName = "catalog-incomplete.partial"
)

// catalogNameRE matches exactly the names SnapshotCatalog writes. Nothing
// else in the folder is ever deleted.
var catalogNameRE = regexp.MustCompile(`^catalog-\d{8}T\d{6}Z\.db$`)

// ErrCatalogUnreadable marks a failure on this Mac, before the drive was
// touched: the catalog could not be read, or not copied to a temporary file.
var ErrCatalogUnreadable = errors.New("reading the catalog")

// copyToDrive is a var so tests can interrupt the write to the drive.
var copyToDrive = copyAndSync

// CatalogDir is where catalog snapshots go on the backup drive:
// <backupPath>/catalog, beside (never inside) the originals/ that rclone
// copies and card verification reads.
func CatalogDir(backupPath string) string {
	return filepath.Join(backupPath, "catalog")
}

// CatalogResult is what SnapshotCatalog did.
type CatalogResult struct {
	Path      string // the new snapshot, or the existing one when Unchanged
	Unchanged bool   // the newest snapshot already holds the same content
	Pruned    int    // old snapshots deleted
	// PruneErr is set when the new snapshot is safe but tidying up old ones
	// went wrong. Not a failure of the snapshot.
	PruneErr error
}

// SnapshotCatalog saves a dated snapshot of the live catalog at catalogPath on
// the backup drive.
//
// The snapshot is made and checked on the local disk, copied to the drive
// under a temporary name, flushed, read back, and only then renamed into
// place. A drive pulled out at any point leaves at worst a .partial file;
// earlier snapshots are not touched until the new one is in place.
func SnapshotCatalog(catalogPath, backupPath string, now time.Time) (CatalogResult, error) {
	if !IsDriveMounted(backupPath) {
		return CatalogResult{}, errors.New("backup drive is not connected")
	}

	tmpDir, err := os.MkdirTemp("", "framelog-catalog-")
	if err != nil {
		return CatalogResult{}, fmt.Errorf("%w: %w", ErrCatalogUnreadable, err)
	}
	defer os.RemoveAll(tmpDir)
	local := filepath.Join(tmpDir, "catalog.db")
	if err := db.Snapshot(catalogPath, local); err != nil {
		return CatalogResult{}, fmt.Errorf("%w: %w", ErrCatalogUnreadable, err)
	}

	// Mkdir, not MkdirAll: if the drive vanished since the check above, this
	// must fail rather than recreate its mount point on the internal disk.
	dir := CatalogDir(backupPath)
	if err := os.Mkdir(dir, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
		return CatalogResult{}, err
	}
	existing, err := listCatalogSnapshots(dir)
	if err != nil {
		return CatalogResult{}, err
	}
	if n := len(existing); n > 0 {
		newest := filepath.Join(dir, existing[n-1])
		if sameCatalog(local, newest) {
			return CatalogResult{Path: newest, Unchanged: true}, nil
		}
	}

	final, err := freeCatalogName(dir, now)
	if err != nil {
		return CatalogResult{}, err
	}
	partial := filepath.Join(dir, catalogPartialName)
	if err := os.Remove(partial); err != nil && !errors.Is(err, os.ErrNotExist) {
		return CatalogResult{}, err
	}
	if err := writeVerified(local, partial); err != nil {
		os.Remove(partial) //nolint:errcheck — the next run removes it too
		return CatalogResult{}, err
	}
	if err := os.Rename(partial, final); err != nil {
		os.Remove(partial) //nolint:errcheck
		return CatalogResult{}, err
	}
	syncDir(dir)

	res := CatalogResult{Path: final}
	res.Pruned, res.PruneErr = pruneCatalogSnapshots(dir, filepath.Base(final))
	return res, nil
}

// listCatalogSnapshots returns our snapshot file names, oldest first.
func listCatalogSnapshots(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir) // sorted by name, so by date
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.Type().IsRegular() && catalogNameRE.MatchString(e.Name()) {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

// sameCatalog reports whether the snapshot on the drive is intact and holds
// the same content as local. Any doubt is a no: the cost is one extra copy.
func sameCatalog(local, onDrive string) bool {
	if db.CheckIntegrity(onDrive) != nil {
		return false
	}
	a, errA := db.SnapshotDigest(local)
	b, errB := db.SnapshotDigest(onDrive)
	return errA == nil && errB == nil && a == b
}

// freeCatalogName returns the path for a snapshot taken at now, moving on a
// second at a time if that name is taken: a rename would replace it.
func freeCatalogName(dir string, now time.Time) (string, error) {
	for {
		p := filepath.Join(dir, "catalog-"+now.UTC().Format(catalogTimeLayout)+".db")
		_, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			return p, nil
		}
		if err != nil {
			return "", err
		}
		now = now.Add(time.Second)
	}
}

// writeVerified copies src (already integrity-checked) to dst and proves the
// bytes arrived.
func writeVerified(src, dst string) error {
	if err := copyToDrive(src, dst); err != nil {
		return err
	}
	want, err := hasher.HashFile(src)
	if err != nil {
		return err
	}
	got, err := hasher.HashFile(dst)
	if err != nil {
		return err
	}
	if got != want {
		return errors.New("the copy on the backup drive does not match the catalog")
	}
	return nil
}

func copyAndSync(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// syncDir flushes the rename. Best effort: not every file system a backup
// drive may use supports syncing a directory, and the data itself is flushed.
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		d.Sync() //nolint:errcheck
		d.Close()
	}
}

// pruneCatalogSnapshots deletes the oldest snapshots beyond
// MaxCatalogSnapshots. Framelog never removes photos from the catalog, so an
// old snapshot listing more photos than the new one means the catalog was
// emptied or damaged since; that snapshot stays however old it is. So does one
// that cannot be read. The snapshot just written (keep) is never a candidate,
// even if the clock was set back and its name sorts first.
func pruneCatalogSnapshots(dir, keep string) (int, error) {
	names, err := listCatalogSnapshots(dir)
	if err != nil {
		return 0, err
	}
	excess := len(names) - MaxCatalogSnapshots
	if excess <= 0 {
		return 0, nil
	}
	current, err := db.SnapshotPhotoCount(filepath.Join(dir, keep))
	if err != nil {
		return 0, err
	}
	pruned := 0
	var errs []error
	for _, name := range names[:excess] {
		if name == keep {
			continue
		}
		p := filepath.Join(dir, name)
		n, err := db.SnapshotPhotoCount(p)
		if err != nil {
			errs = append(errs, fmt.Errorf("kept unreadable %s: %w", name, err))
			continue
		}
		if n > current {
			continue
		}
		if err := os.Remove(p); err != nil {
			errs = append(errs, err)
			continue
		}
		pruned++
	}
	return pruned, errors.Join(errs...)
}
