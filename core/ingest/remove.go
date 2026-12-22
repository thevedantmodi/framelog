package ingest

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/thevedantmodi/framelog/core/activity"
	"github.com/thevedantmodi/framelog/core/backup"
	"github.com/thevedantmodi/framelog/core/cardverify"
	"github.com/thevedantmodi/framelog/core/config"
	"github.com/thevedantmodi/framelog/core/db"
	"github.com/thevedantmodi/framelog/core/logging"
)

// Errors of RemovePhotos. The strings are the wire error codes (PROTOCOL.md §14).
var (
	ErrOutsideLibrary   = errors.New("outside_library")
	ErrWholeLibrary     = errors.New("whole_library")
	ErrSelectionChanged = errors.New("selection_changed")
	ErrBackupNotMounted = errors.New("backup_not_connected")
	ErrTrashUnavailable = errors.New("trash_unavailable")
)

// trashCandidates is where macOS keeps its trash command (macOS 15 and later).
// Package-level var so FindTrash tests can force the LookPath branch.
var trashCandidates = []string{"/usr/bin/trash"}

// FindTrash returns the path to macOS's trash command, which moves files to the
// Trash of whatever volume they are on.
func FindTrash() (string, error) {
	for _, p := range trashCandidates {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	if p, err := exec.LookPath("trash"); err == nil {
		return p, nil
	}
	return "", errors.New("trash not found (it comes with macOS 15 and later)")
}

// Removal says which photos RemovePhotos should act on.
type Removal struct {
	Paths      []string // files or folders inside originals/
	FromBackup bool     // also move the backup drive's copies to its Trash
	DryRun     bool     // only count
	// Expected is the photo count a dry run gave. A real run that finds a
	// different number changes nothing: the user agreed to something else.
	Expected int
}

// RemovalResult describes the selection and, after a real run, the outcome.
type RemovalResult struct {
	Photos    int
	Bytes     int64
	FileTypes string // "CR3 799"
	OnBackup  int    // how many also have a copy on the connected backup drive
	Removed   int
	Failed    int // still in the library
}

// removalBatch is how many photos go to one trash command. Small enough that a
// crash part-way leaves little half done.
const removalBatch = 50

type libraryPhoto struct {
	rel      string   // path below originals/
	sidecars []string // likewise
	size     int64
}

func (l libraryPhoto) all() []string { return append([]string{l.rel}, l.sidecars...) }

// RemovePhotos moves photos and their sidecars from the library to the Trash
// and forgets them in the catalog. Photos the catalog doesn't list are removed
// the same way. Nothing is ever deleted outright: a file that can't go to the
// Trash stays where it is, with its catalog row.
//
// Per batch the backup copy goes first and the library file last, so whatever
// interrupts it, the photo is still in the library: it can be selected again,
// and the next backup copies it back. The catalog row goes just before the
// library file. The other way round, a crash could leave a row without a file,
// and ingest would then refuse to import that photo again.
//
// It shares RunIngest's running flag. It is a direct request, so it also works
// while paused.
func (p *Pipeline) RemovePhotos(req Removal) (RemovalResult, error) {
	// A card run copies or verifies without holding the running flag. A verdict
	// must not count library files that are being removed.
	if p.Activity.Snapshot().Phase != activity.PhaseIdle || !p.TryAcquire() {
		return RemovalResult{}, ErrIngestAlreadyRunning
	}
	defer p.Release()

	photos, err := p.selectPhotos(req.Paths)
	if err != nil {
		return RemovalResult{}, err
	}
	backupPath := p.getBackupPath()
	mounted := backupPath != "" && backup.IsDriveMounted(backupPath)
	backupRoot := backup.DestDir(backupPath)

	res := RemovalResult{Photos: len(photos)}
	types := map[string]int{}
	for _, ph := range photos {
		res.Bytes += ph.size
		types[strings.ToUpper(strings.TrimPrefix(filepath.Ext(ph.rel), "."))]++
		if mounted && exists(filepath.Join(backupRoot, ph.rel)) {
			res.OnBackup++
		}
	}
	res.FileTypes = cardverify.FormatTypes(types)
	if req.DryRun {
		return res, nil
	}
	switch {
	case res.Photos != req.Expected:
		return res, ErrSelectionChanged
	case req.FromBackup && !mounted:
		return res, ErrBackupNotMounted
	case p.TrashPath == "":
		return res, ErrTrashUnavailable
	}

	for start := 0; start < len(photos); start += removalBatch {
		batch := photos[start:min(start+removalBatch, len(photos))]
		if req.FromBackup {
			batch = p.trashPhotos(backupRoot, batch)
			// Unplugged half-way: its files look gone, but nothing says they
			// reached the Trash.
			if !backup.IsDriveMounted(backupPath) {
				p.Logger.Log(logging.PrefixCore, "removal stopped: the backup drive was disconnected")
				break
			}
		}
		rows, err := db.TakePhotos(p.DB, p.absPaths(batch))
		if err != nil {
			p.Logger.Log(logging.PrefixCore, fmt.Sprintf("removal stopped: catalog: %v", err))
			break
		}
		gone := p.trashPhotos(p.OriginalsPath, batch)
		res.Removed += len(gone)
		p.restoreRows(rows)
	}
	res.Failed = res.Photos - res.Removed
	where := "the Trash"
	if req.FromBackup {
		where = "the Trash, with their backup copies"
	}
	p.Logger.Log(logging.PrefixCore, fmt.Sprintf(
		"removed %d photo(s) from the library to %s (%d failed)", res.Removed, where, res.Failed))
	return res, nil
}

func (p *Pipeline) absPaths(photos []libraryPhoto) []string {
	out := make([]string, len(photos))
	for i, ph := range photos {
		out[i] = filepath.Join(p.OriginalsPath, ph.rel)
	}
	return out
}

// restoreRows puts back the catalog rows of photos that are still in the library.
func (p *Pipeline) restoreRows(rows []db.Photo) {
	for _, r := range rows {
		if !exists(r.ImportedPath) {
			continue
		}
		if err := db.InsertPhoto(p.DB, r); err != nil {
			p.Logger.Log(logging.PrefixCore, fmt.Sprintf("WARN could not restore the catalog row of %s: %v", r.ImportedPath, err))
		}
	}
}

// trashPhotos moves the photos' files below root to the Trash and returns the
// photos that are not there any more, including ones that never were. Whether a
// file is gone decides, not the exit code: one failure must not hide the rest.
func (p *Pipeline) trashPhotos(root string, photos []libraryPhoto) []libraryPhoto {
	var files []string
	for _, ph := range photos {
		for _, rel := range ph.all() {
			if f := filepath.Join(root, rel); exists(f) {
				files = append(files, f)
			}
		}
	}
	if len(files) > 0 {
		if out, err := exec.Command(p.TrashPath, files...).CombinedOutput(); err != nil {
			p.Logger.Log(logging.PrefixCore, fmt.Sprintf("trash: %v: %s", err, strings.TrimSpace(string(out))))
		}
	}
	var gone []libraryPhoto
	for _, ph := range photos {
		if f := filepath.Join(root, ph.rel); exists(f) {
			p.Logger.Log(logging.PrefixCore, "not removed: "+f)
		} else {
			gone = append(gone, ph)
		}
	}
	return gone
}

// exists is true unless path is known not to exist: an unreadable file must
// never be taken for a removed one.
func exists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

// selectPhotos lists the photos and videos in the chosen files and folders,
// each once, with the sidecars that belong only to them. Hidden files, links and
// other file types are left alone.
func (p *Pipeline) selectPhotos(paths []string) ([]libraryPhoto, error) {
	root, err := filepath.EvalSymlinks(p.OriginalsPath)
	if err != nil {
		return nil, err
	}
	var photos []libraryPhoto
	chosen := map[string]bool{}
	add := func(path string, fi fs.FileInfo) {
		rel, err := filepath.Rel(root, path)
		if err != nil || chosen[rel] || !fi.Mode().IsRegular() || hidden(path) ||
			!config.IsOutgestExtension(filepath.Ext(path)) {
			return
		}
		chosen[rel] = true
		photos = append(photos, libraryPhoto{rel: rel, size: fi.Size()})
	}
	for _, path := range paths {
		if !filepath.IsAbs(path) {
			return nil, ErrOutsideLibrary
		}
		if path, err = filepath.EvalSymlinks(path); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil, ErrSelectionChanged
			}
			return nil, err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, ErrOutsideLibrary
		}
		if rel == "." {
			return nil, ErrWholeLibrary
		}
		err = filepath.WalkDir(path, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if hidden(path) {
					return filepath.SkipDir
				}
				return nil
			}
			fi, err := d.Info()
			if err != nil {
				return err
			}
			add(path, fi)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	// A sidecar goes along unless another photo with the same name stays, such
	// as a DNG an editor made from the RAW.
	type group struct {
		sidecars []string
		keep     bool
	}
	folders := map[string]map[string]*group{}
	for i := range photos {
		rel := photos[i].rel
		dir := filepath.Dir(rel)
		groups, ok := folders[dir]
		if !ok {
			groups = map[string]*group{}
			entries, err := os.ReadDir(filepath.Join(root, dir))
			if err != nil {
				return nil, err
			}
			for _, e := range entries {
				g := groups[stem(e.Name())]
				if g == nil {
					g = &group{}
					groups[stem(e.Name())] = g
				}
				name := filepath.Join(dir, e.Name())
				switch ext := strings.ToLower(filepath.Ext(name)); {
				case !e.Type().IsRegular():
				case ext == ".xmp" || ext == config.NRTMetaExtension:
					g.sidecars = append(g.sidecars, name)
				case !chosen[name]:
					g.keep = true
				}
			}
			folders[dir] = groups
		}
		if g := groups[stem(filepath.Base(rel))]; g != nil && !g.keep {
			photos[i].sidecars = g.sidecars
			g.sidecars = nil // RAW+JPEG with one sidecar: list it once
		}
	}
	return photos, nil
}

func stem(name string) string { return strings.TrimSuffix(name, filepath.Ext(name)) }

func hidden(path string) bool { return strings.HasPrefix(filepath.Base(path), ".") }
