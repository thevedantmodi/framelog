// Package outgest organises Lightroom exports from processed/ into YYYY/MM
// subdirectories and marks the matching catalog rows as "published". It mirrors
// the Python predecessor's outgest.py but with one key fix: status is now
// actually set (the old code read the hash prefix from the filename and then
// never used it to update the DB).
package outgest

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/thevedantmodi/framelog/core/config"
	"github.com/thevedantmodi/framelog/core/db"
	"github.com/thevedantmodi/framelog/core/exif"
	"github.com/thevedantmodi/framelog/core/hasher"
	"github.com/thevedantmodi/framelog/core/logging"
)

// ErrOutgestAlreadyRunning is returned by RunOutgest when another invocation is
// in progress. String value matches the wire error code convention from
// PROTOCOL.md §3 (same pattern as ingest's ErrIngestAlreadyRunning).
var ErrOutgestAlreadyRunning = errors.New("outgest_already_running")

// ErrOutgestPaused is returned by RunOutgest when the pipeline has been paused
// via Pause(). Mirrors ingest.ErrIngestPaused.
var ErrOutgestPaused = errors.New("outgest_paused")

// Runner is the minimal interface consumers of outgest need. *Pipeline satisfies
// it. Defined here so packages that depend on outgest behaviour (outgestwatcher,
// ipc) can accept a fake in tests without a full Pipeline.
// Paused lets callers that trigger outgest automatically check state before
// acting, so automatic triggers don't silently discard work while paused.
type Runner interface {
	RunOutgest() (Counts, error)
	Paused() bool
}

// Result describes the outcome of a single OrganizeFile call.
type Result string

const (
	ResultMoved   Result = "moved"
	ResultSkipped Result = "skipped"
	ResultFailed  Result = "failed"
	// ResultMovedNewVersion is a move where a different file already had the
	// name, such as a re-export: it was filed next to it as "name-2.jpg".
	ResultMovedNewVersion Result = "moved_new_version"
)

// Counts tallies the per-run outcomes. Moved includes NewVersions.
type Counts struct{ Moved, NewVersions, Skipped, Failed int }

// Pipeline holds resolved dependencies for an outgest run.
type Pipeline struct {
	DB            *sql.DB
	Logger        *logging.Logger
	ProcessedPath string
	ExiftoolPath  string

	mu      sync.Mutex
	running bool
	paused  atomic.Bool
}

// Pause prevents new RunOutgest calls from starting. An in-flight run (if
// any) completes normally.
func (p *Pipeline) Pause() { p.paused.Store(true) }

// Resume clears the paused flag set by Pause.
func (p *Pipeline) Resume() { p.paused.Store(false) }

// Paused reports whether the pipeline is currently paused. Checked by
// outgestwatcher before scanning processed/, so automatic triggers don't
// silently discard work while paused.
func (p *Pipeline) Paused() bool { return p.paused.Load() }

// TryAcquire attempts to mark RunOutgest as running. Returns true when the
// pipeline was idle and the flag is now set; returns false without blocking
// when another call is already in progress. Exported so tests can exercise
// the locking primitive in isolation.
func (p *Pipeline) TryAcquire() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.running {
		return false
	}
	p.running = true
	return true
}

// Release clears the running flag set by TryAcquire. Exported to pair with
// TryAcquire in tests.
func (p *Pipeline) Release() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.running = false
}

// OutgestRunning reports whether a RunOutgest call is currently in progress.
// Mirrors ingest.Pipeline.IngestRunning — used by the IPC status handler.
func (p *Pipeline) OutgestRunning() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.running
}

// captureLayout is exiftool's DateTimeOriginal format, identical to what
// ingest.go uses — both packages parse the same exif.Metadata.CaptureDate.
const captureLayout = "2006:01:02 15:04:05"

// OrganizeFile moves path into a YYYY/MM subdirectory derived from its EXIF
// capture date, then marks the matching catalog row as "published" using the
// 8-char hash prefix embedded in the filename.
//
// Steps:
//  1. ReadExif for CaptureDate; parse year/month.
//  2. Build destDir as a sibling YYYY/MM of the file's current location.
//     os.Rename is safe here because source and dest are on the same
//     filesystem — destDir is always under filepath.Dir(path), never a
//     cross-volume move.
//  3. If dest already exists with the same content → ResultSkipped (idempotent
//     on repeated runs). With different content, such as a re-export, the
//     next free "name-2.jpg", "name-3.jpg" … is used. Nothing filed earlier
//     is ever replaced.
//  4. MkdirAll + Rename.
//  5. Extract hash8 from filename; if found, UpdateStatusByHashPrefix →
//     StatusPublished. A false return (no DB row) is silently ignored —
//     the file may predate the catalog.
//  6. Return ResultMoved, or ResultMovedNewVersion.
func (p *Pipeline) OrganizeFile(path string) (Result, error) {
	// Step 1: capture date for the YYYY/MM destination.
	meta, err := exif.ReadExif(path, p.ExiftoolPath)
	if err != nil {
		return p.fail(path, fmt.Errorf("exif: %w", err))
	}
	captureTime, err := time.ParseInLocation(captureLayout, meta.CaptureDate, time.Local)
	if err != nil {
		return p.fail(path, fmt.Errorf("parse capture date %q: %w", meta.CaptureDate, err))
	}

	// Step 2: destDir is a sibling of the source file's directory — same
	// filesystem as source, so os.Rename never crosses a volume boundary.
	destDir := filepath.Join(
		filepath.Dir(path),
		fmt.Sprintf("%04d", captureTime.Year()),
		fmt.Sprintf("%02d", int(captureTime.Month())),
	)

	// Step 3: already organized on a previous run → idempotent skip.
	dest, version, err := freeName(path, destDir)
	if err != nil {
		return p.fail(path, fmt.Errorf("compare with filed copy: %w", err))
	}
	if dest == "" {
		return ResultSkipped, nil
	}

	// Step 4: create the subdirectory and move the file.
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return p.fail(path, fmt.Errorf("mkdir %s: %w", destDir, err))
	}
	if err := os.Rename(path, dest); err != nil {
		return p.fail(path, fmt.Errorf("rename to %s: %w", dest, err))
	}

	// Step 5: update catalog status if the filename contains a hash8 segment.
	if hash8, ok := db.ExtractHashPrefix(filepath.Base(path)); ok {
		_, err := db.UpdateStatusByHashPrefix(p.DB, hash8, db.StatusPublished)
		if err != nil {
			// A real DB error (not "no row matched") — log and fail so the
			// caller knows the move succeeded but the status update didn't.
			return p.fail(dest, fmt.Errorf("update status: %w", err))
		}
		// false return (no row matched) is silently ignored per spec.
	}

	if version > 1 {
		p.Logger.Log(logging.PrefixOutgest, fmt.Sprintf(
			"filed as a new version: %s → %04d/%02d/%s",
			filepath.Base(path), captureTime.Year(), int(captureTime.Month()), filepath.Base(dest)))
		return ResultMovedNewVersion, nil
	}
	return ResultMoved, nil
}

// freeName returns where path goes in destDir and which version of that name it
// is: 1 for its own name, 2 for "name-2.jpg" and so on. dest is "" when one of
// the versions already there has the same content.
func freeName(path, destDir string) (dest string, version int, err error) {
	base := filepath.Base(path)
	ext := filepath.Ext(base)
	dest = filepath.Join(destDir, base)
	for version = 1; ; version++ {
		if version > 1 {
			dest = filepath.Join(destDir, fmt.Sprintf("%s-%d%s", strings.TrimSuffix(base, ext), version, ext))
		}
		if _, err := os.Lstat(dest); errors.Is(err, os.ErrNotExist) {
			return dest, version, nil
		} else if err != nil {
			return "", 0, err
		}
		same, err := sameContent(path, dest)
		if err != nil {
			return "", 0, err
		}
		if same {
			return "", 0, nil
		}
	}
}

// sameContent compares sizes first, so two versions of a large export are
// almost never read in full.
func sameContent(a, b string) (bool, error) {
	fa, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	fb, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	if fa.Size() != fb.Size() {
		return false, nil
	}
	ha, err := hasher.HashFile(a)
	if err != nil {
		return false, err
	}
	hb, err := hasher.HashFile(b)
	return ha == hb, err
}

// fail logs the failure and returns ResultFailed.
func (p *Pipeline) fail(path string, err error) (Result, error) {
	p.Logger.Log(logging.PrefixOutgest,
		fmt.Sprintf("FAILED %s: %v", filepath.Base(path), err))
	return ResultFailed, err
}

// RunOutgest reads the top level of ProcessedPath and of each of
// config.ExportDirs (never deeper — files already organized into YYYY/MM
// subdirs must not be re-scanned), filters with config.IsExportIn, which is
// config.IsOutgestExtension (a superset of the import types — see the note
// there on why the export list is wider than the import list), and calls
// OrganizeFile on each. Returns ErrOutgestAlreadyRunning immediately if
// another call is in progress.
func (p *Pipeline) RunOutgest() (Counts, error) {
	if p.Paused() {
		return Counts{}, ErrOutgestPaused
	}
	if !p.TryAcquire() {
		return Counts{}, ErrOutgestAlreadyRunning
	}
	defer p.Release()

	// Collect plain files with outgest-eligible extensions, sorted for deterministic
	// order matching Python's sorted(processed.iterdir()).
	var files []string
	for _, dir := range append([]string{""}, config.ExportDirs...) {
		entries, err := os.ReadDir(filepath.Join(p.ProcessedPath, dir))
		if dir != "" && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return Counts{}, fmt.Errorf("outgest: readdir %s: %w", filepath.Join(p.ProcessedPath, dir), err)
		}
		for _, e := range entries {
			if !e.IsDir() && config.IsExportIn(dir, filepath.Ext(e.Name())) {
				files = append(files, filepath.Join(p.ProcessedPath, dir, e.Name()))
			}
		}
	}
	sort.Strings(files)

	var counts Counts
	for _, f := range files {
		switch result, _ := p.OrganizeFile(f); result {
		case ResultMoved:
			counts.Moved++
		case ResultSkipped:
			counts.Skipped++
		case ResultMovedNewVersion:
			counts.Moved++
			counts.NewVersions++
		case ResultFailed:
			counts.Failed++
		}
	}

	p.Logger.Log(logging.PrefixOutgest,
		fmt.Sprintf("Done: %d moved, %d skipped, %d failed",
			counts.Moved, counts.Skipped, counts.Failed))

	return counts, nil
}
