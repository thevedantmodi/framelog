// Package ingest copies photos from inbox/ to originals/, writes XMP sidecars,
// records them in the catalog DB, and commits the originals git repo after a
// successful batch. This is the first orchestration layer — it wires together
// every Phase 1 package (hasher, exif, xmp, db, gitops, logging) without
// duplicating any logic from them.
//
// The invariant this package is built around is "copy before delete": the
// source file in inbox/ is only removed after the DB insert succeeds. If any
// earlier step fails, the source stays in inbox so the next RunIngest call can
// safely retry it. Don't reorder the steps in ImportFile without thinking
// carefully about what that retry story looks like.
package ingest

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/thevedantmodi/framelog/core/activity"
	"github.com/thevedantmodi/framelog/core/backup"
	"github.com/thevedantmodi/framelog/core/config"
	"github.com/thevedantmodi/framelog/core/db"
	"github.com/thevedantmodi/framelog/core/exif"
	"github.com/thevedantmodi/framelog/core/gitops"
	"github.com/thevedantmodi/framelog/core/hasher"
	"github.com/thevedantmodi/framelog/core/logging"
	"github.com/thevedantmodi/framelog/core/nrtmeta"
	"github.com/thevedantmodi/framelog/core/rclonerun"
	"github.com/thevedantmodi/framelog/core/xmp"
)

// ErrIngestAlreadyRunning is returned by RunIngest when another invocation is
// in progress. The string value matches the wire error code in PROTOCOL.md §3
// exactly so the socket handler (FL-302) can use err.Error() as the JSON
// "error" field with no mapping table.
var ErrIngestAlreadyRunning = errors.New("ingest_already_running")

// ErrIngestPaused is returned by RunIngest when the pipeline has been paused
// via Pause(). String value matches the wire error code convention (same
// pattern as ErrIngestAlreadyRunning) so the socket handler can use
// err.Error() directly as the JSON "error" field.
var ErrIngestPaused = errors.New("ingest_paused")

// ErrBackupNotConfigured is returned by RunBackup when no backup path is set.
// Wire-string convention as above (PROTOCOL.md §3 backup_now).
var ErrBackupNotConfigured = errors.New("backup_not_configured")

// Runner is the minimal interface consumers of ingest need. *Pipeline satisfies
// it. Defined here so packages that depend on ingest behaviour (sdcard, ipc)
// can accept a fake implementation in tests without wiring up a full Pipeline
// with real exiftool/git/pmset. Paused lets sdcard, which triggers ingest
// automatically, check state before copying DCIM contents, rather than losing
// the signal to a paused RunIngest call.
type Runner interface {
	RunIngest() (Counts, error)
	Paused() bool
}

// Pipeline holds resolved dependencies for an ingest run. Binary paths
// (ExiftoolPath, GitPath, PmsetPath) are resolved once by the caller via the
// Find* functions in each package and reused across every file in the batch —
// FindExiftool/FindGit/FindPmset are never called per-file inside this package.
type Pipeline struct {
	DB            *sql.DB
	Logger        *logging.Logger
	InboxPath     string
	OriginalsPath string
	ExiftoolPath  string
	GitPath       string
	PmsetPath     string
	RclonePath    string
	TrashPath     string // FindTrash; "" = photos can't be removed
	BackupPath    string // initial value; SetBackupPath overrides at runtime

	// XMPSync, when true, writes a .xmp sidecar next to each import and
	// commits/pushes originals/ after every run (config.UserConfig.XMPSync).
	// When false neither happens and GitPath/PmsetPath are unused.
	XMPSync bool

	// OnFileWritten, when non-nil, is called with the destination path of every
	// file this pipeline writes into OriginalsPath (the copied photo and its XMP
	// sidecar). main wires it to xmpwatcher.Watcher.Suppress so ingest's own
	// writes don't trigger the watcher and flip fresh imports to status
	// "edited" (PROTOCOL.md §1: edited means Lightroom wrote to the file).
	OnFileWritten func(path string)

	// Activity, when non-nil, receives live progress for the status IPC
	// command (importing N/M, backing up N). Nil-safe.
	Activity *activity.Tracker

	mu                 sync.Mutex
	running            bool
	paused             atomic.Bool
	backupPathOverride atomic.Pointer[string]
	// failCounts tracks consecutive ImportFile failures per source path.
	// In-memory only: a daemon restart grants a fresh set of attempts, which
	// is deliberate — transient failures deserve retries, and a truly
	// poisoned file just takes one more cycle to reach quarantine.
	failCounts map[string]int
	// swept is set once leftovers of an earlier, killed process have been
	// removed (sweepPartials). Guarded by the running flag, not mu.
	swept bool
}

// maxImportAttempts is how many failed ImportFile attempts a source file gets
// before being quarantined to inbox/failed/. Without a cap, a zero-byte or
// corrupt file fails on every run forever, spamming the log and inflating the
// failed count each time.
const maxImportAttempts = 3

// Pause prevents new RunIngest calls from starting. An in-flight run (if any)
// completes normally — Pause only blocks future starts, it does not cancel
// work already underway.
func (p *Pipeline) Pause() { p.paused.Store(true) }

// Resume clears the paused flag set by Pause.
func (p *Pipeline) Resume() { p.paused.Store(false) }

// Paused reports whether the pipeline is currently paused. Checked by
// sdcard before copying from the card, so automatic triggers don't silently discard work while paused.
func (p *Pipeline) Paused() bool { return p.paused.Load() }

// SetBackupPath updates the backup path at runtime (thread-safe). Overrides
// the BackupPath field set at construction for all subsequent RunIngest calls.
func (p *Pipeline) SetBackupPath(path string) {
	p.backupPathOverride.Store(&path)
}

// getBackupPath returns the current effective backup path.
func (p *Pipeline) getBackupPath() string {
	if v := p.backupPathOverride.Load(); v != nil {
		return *v
	}
	return p.BackupPath
}

// TryAcquire attempts to mark RunIngest as running. Returns true and sets the
// flag when the pipeline is idle; returns false without blocking when it is
// already running. Exported so tests can exercise the locking primitive in
// isolation without racing against real file I/O timing.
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

// IngestRunning reports whether a RunIngest call is currently in progress.
// Used by the IPC status handler (FL-302) to populate the ingest_running field
// without blocking on any long-running pipeline method.
func (p *Pipeline) IngestRunning() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.running
}

// Result describes the outcome of a single ImportFile call.
type Result string

const (
	ResultImported Result = "imported"
	ResultSkipped  Result = "skipped"
	ResultFailed   Result = "failed"
)

// Counts tallies the per-run outcomes.
type Counts struct{ Imported, Skipped, Failed int }

// captureLayout is exiftool's DateTimeOriginal format. exif.go guarantees
// Metadata.CaptureDate is always in this layout (mtime fallback uses the same).
const captureLayout = "2006:01:02 15:04:05"

// ImportFile imports one file from inbox to originals following the
// copy-before-delete sequence. Steps are numbered to match the spec so
// reviewers can verify ordering at a glance.
func (p *Pipeline) ImportFile(srcPath, batchID string) (Result, error) {
	// 1. Hash.
	hash, err := hasher.HashFile(srcPath)
	if err != nil {
		return p.fail(srcPath, fmt.Errorf("hash: %w", err))
	}

	// 2. Dedup check — move the source to inbox/duplicates/ so it is not
	// re-hashed and re-skipped on every future run (the photo bytes are
	// already safe in originals/).
	exists, err := db.HashExists(p.DB, hash)
	if err != nil {
		return p.fail(srcPath, fmt.Errorf("dedup check: %w", err))
	}
	if exists {
		p.moveToDuplicates(srcPath)
		return ResultSkipped, nil
	}

	// 3. EXIF read using the caller-resolved binary path.
	meta, err := exif.ReadExif(srcPath, p.ExiftoolPath)
	if err != nil {
		return p.fail(srcPath, fmt.Errorf("exif: %w", err))
	}

	// 3b. Sony NonRealTimeMeta sidecar, when the clip came off a card's
	// PRIVATE/M4ROOT/CLIP directory. It wins over exiftool for both fields it
	// provides: the MP4's QuickTime CreateDate is UTC with no offset (so it
	// files an evening shoot under the wrong day), and the container names no
	// camera body at all. A missing or malformed sidecar is not a failure —
	// the clip still imports on whatever exiftool returned.
	sidecarPath := nrtmeta.FindSidecar(srcPath)
	if sidecarPath != "" {
		nrt, nrtErr := nrtmeta.Parse(sidecarPath)
		if nrtErr != nil {
			p.Logger.Log(logging.PrefixIngest,
				fmt.Sprintf("WARN ignoring sidecar %s: %v", filepath.Base(sidecarPath), nrtErr))
		} else {
			if !nrt.CreationDate.IsZero() {
				meta.CaptureDate = nrt.CreationDate.Format(captureLayout)
			}
			if nrt.CameraModel != "" {
				model := nrt.CameraModel
				meta.CameraModel = &model
			}
		}
	}

	// 4. Parse CaptureDate to get calendar components for the dest path.
	captureTime, err := time.ParseInLocation(captureLayout, meta.CaptureDate, time.Local)
	if err != nil {
		return p.fail(srcPath, fmt.Errorf("parse capture date %q: %w", meta.CaptureDate, err))
	}

	// 5. Build dest path: originals/YYYY/MM/DD/YYYYMMDD_HHMMSS_<hash8><ext>.
	ext := strings.ToLower(filepath.Ext(srcPath))
	filename := fmt.Sprintf("%s_%s%s", captureTime.Format("20060102_150405"), hash[:8], ext)
	destDir := filepath.Join(p.OriginalsPath,
		captureTime.Format("2006"),
		captureTime.Format("01"),
		captureTime.Format("02"),
	)
	dest := filepath.Join(destDir, filename)

	// 6. Mkdir.
	if err := mkdirAllSync(destDir, p.OriginalsPath); err != nil {
		return p.fail(srcPath, fmt.Errorf("mkdir %s: %w", destDir, err))
	}

	// 7. Copy (not rename/move — source stays in inbox until step 9 succeeds).
	// Suppress the watcher before dest appears: fsnotify delivers the event
	// moments after the rename, so registering afterwards would race.
	if err := copyFile(srcPath, dest, func() {
		if p.OnFileWritten != nil {
			p.OnFileWritten(dest)
		}
	}); err != nil {
		return p.fail(srcPath, fmt.Errorf("copy to %s: %w", dest, err))
	}

	// 7b. Carry the NonRealTimeMeta sidecar over next to the imported clip.
	// originals/.gitignore tracks only *.xmp, so this stays untracked — it is
	// kept for what exiftool and the XMP cannot express (lens, LUT reference,
	// gyro/gamma acquisition records) if the clip is ever re-examined.
	// Best-effort: a failed sidecar copy must not fail an otherwise good import.
	if sidecarPath != "" {
		destSidecar := strings.TrimSuffix(dest, filepath.Ext(dest)) + config.NRTMetaExtension
		if err := copyFile(sidecarPath, destSidecar, nil); err != nil {
			p.Logger.Log(logging.PrefixIngest,
				fmt.Sprintf("WARN could not copy sidecar %s: %v", filepath.Base(sidecarPath), err))
		}
	}

	// 8. XMP sidecar next to the dest file — skipped for formats that embed XMP
	// internally (see config.EmbeddedXMPExtensions). Writing a sidecar next to
	// those files causes Lightroom to read the sidecar and ignore the embedded
	// data, hiding develop edits. Only with XMP sync on.
	if p.XMPSync && !config.EmbeddedXMPExtensions[ext] {
		if p.OnFileWritten != nil {
			p.OnFileWritten(strings.TrimSuffix(dest, ext) + ".xmp")
		}
		if _, err := xmp.WriteXMP(dest, batchID, meta.CameraModel); err != nil {
			return p.fail(srcPath, fmt.Errorf("xmp: %w", err))
		}
	}

	// 9. DB insert. GPS fields flow straight from Metadata — this is the fix for
	// the Python predecessor's bug where exiftool read coordinates and they were
	// silently dropped before reaching the database (never wired into the insert).
	photo := db.Photo{
		Hash:             hash,
		OriginalFilename: filepath.Base(srcPath),
		ImportedPath:     dest,
		CameraModel:      meta.CameraModel,
		CaptureDate:      meta.CaptureDate,
		ImportTimestamp:  time.Now().UTC().Format(time.RFC3339),
		GPSLat:           meta.GPSLat, // nil when absent, not 0.0
		GPSLon:           meta.GPSLon,
		// Best-effort: a failure only means this file is not recognised by
		// the instant card preview, which then copies it again (harmless —
		// ingest dedups by full hash).
		QuickHash: quickHashOrEmpty(srcPath),
	}
	if err := db.InsertPhoto(p.DB, photo); err != nil {
		// UNIQUE constraint means a previous ingest already recorded this hash
		// (e.g. originals/ was wiped but catalog.db was not). Treat as duplicate.
		// The dest copy from step 7 stays — it restores the wiped original.
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			p.moveToDuplicates(srcPath)
			return ResultSkipped, nil
		}
		return p.fail(srcPath, fmt.Errorf("db insert: %w", err))
	}

	// 10. Source removal — only reached when every prior step succeeded. The
	// NonRealTimeMeta sidecar goes with the clip: nothing else in the pipeline
	// picks up .xml files, so one left behind would sit in inbox/ forever. It
	// is removed first: if the process dies in between, the clip is still there
	// for the next run to park as a duplicate, and nothing is orphaned.
	if sidecarPath != "" {
		if err := removeFile(sidecarPath); err != nil && !os.IsNotExist(err) {
			p.Logger.Log(logging.PrefixIngest,
				fmt.Sprintf("WARN could not remove sidecar %s: %v", filepath.Base(sidecarPath), err))
		}
	}
	if err := removeFile(srcPath); err != nil {
		// Non-fatal: import is complete; log the cleanup failure and move on.
		p.Logger.Log(logging.PrefixIngest,
			fmt.Sprintf("WARN could not remove source %s: %v", filepath.Base(srcPath), err))
	}

	return ResultImported, nil
}

// parkFile relocates srcPath into InboxPath/<dirName>/ and reports whether
// the move happened. Best-effort: on any error the file stays where it is and
// the error is logged. A basename collision gets a numeric suffix — two
// different card folders can both hold an IMG_0001.JPG.
func (p *Pipeline) parkFile(srcPath, dirName string) bool {
	parkDir := filepath.Join(p.InboxPath, dirName)
	if err := os.MkdirAll(parkDir, 0o755); err != nil {
		p.Logger.Log(logging.PrefixIngest,
			fmt.Sprintf("WARN could not create %s: %v", parkDir, err))
		return false
	}

	base := filepath.Base(srcPath)
	dest := filepath.Join(parkDir, base)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	for i := 1; ; i++ {
		if _, err := os.Stat(dest); os.IsNotExist(err) {
			break
		}
		if i > 100 {
			p.Logger.Log(logging.PrefixIngest,
				fmt.Sprintf("WARN too many name collisions for %s in %s, leaving in inbox", base, parkDir))
			return false
		}
		dest = filepath.Join(parkDir, fmt.Sprintf("%s-%d%s", stem, i, ext))
	}

	if err := os.Rename(srcPath, dest); err != nil {
		p.Logger.Log(logging.PrefixIngest,
			fmt.Sprintf("WARN could not move %s to %s: %v", base, parkDir, err))
		return false
	}

	// A parked clip takes its NonRealTimeMeta sidecar with it, renamed to match
	// the (possibly de-collided) destination stem so the pair stays associated.
	// Left in inbox/ the sidecar would be orphaned: no walk ever collects .xml.
	if sidecar := nrtmeta.FindSidecar(srcPath); sidecar != "" {
		destSidecar := strings.TrimSuffix(dest, filepath.Ext(dest)) + config.NRTMetaExtension
		if err := os.Rename(sidecar, destSidecar); err != nil {
			p.Logger.Log(logging.PrefixIngest,
				fmt.Sprintf("WARN could not move sidecar %s to %s: %v",
					filepath.Base(sidecar), parkDir, err))
		}
	}
	return true
}

// moveToDuplicates parks a confirmed-duplicate source in inbox/duplicates/ so
// subsequent runs don't re-hash and re-skip it forever.
func (p *Pipeline) moveToDuplicates(srcPath string) {
	if p.parkFile(srcPath, config.DuplicatesDirName) {
		p.Logger.Log(logging.PrefixIngest,
			fmt.Sprintf("duplicate %s moved to inbox/%s/",
				filepath.Base(srcPath), config.DuplicatesDirName))
	}
}

// fail logs the failure and returns ResultFailed. The source stays in place
// for a retry on the next run — until it has failed maxImportAttempts times,
// at which point it is quarantined to inbox/failed/ so a poison file cannot
// loop forever.
func (p *Pipeline) fail(srcPath string, err error) (Result, error) {
	p.Logger.Log(logging.PrefixIngest,
		fmt.Sprintf("FAILED %s: %v", filepath.Base(srcPath), err))

	p.mu.Lock()
	if p.failCounts == nil {
		p.failCounts = make(map[string]int)
	}
	p.failCounts[srcPath]++
	attempts := p.failCounts[srcPath]
	p.mu.Unlock()

	if attempts >= maxImportAttempts && p.parkFile(srcPath, config.FailedDirName) {
		p.Logger.Log(logging.PrefixIngest,
			fmt.Sprintf("quarantined %s to inbox/%s/ after %d failed attempts",
				filepath.Base(srcPath), config.FailedDirName, attempts))
		p.clearFailCount(srcPath)
	}
	return ResultFailed, err
}

// clearFailCount forgets the failure tally for srcPath — called when the file
// is quarantined or when a later attempt succeeds, so the map does not grow
// with every path that ever failed once.
func (p *Pipeline) clearFailCount(srcPath string) {
	p.mu.Lock()
	delete(p.failCounts, srcPath)
	p.mu.Unlock()
}

// RunIngest walks InboxPath, imports every supported file, and commits+pushes
// the originals repo when something was imported. Per-file failures are tallied
// in Counts.Failed — they do not cause RunIngest itself to return an error.
// Returns ErrIngestAlreadyRunning immediately if another call is in progress
// (PROTOCOL.md §3: "concurrency is the core's job").
func (p *Pipeline) RunIngest() (Counts, error) {
	if p.Paused() {
		return Counts{}, ErrIngestPaused
	}
	if !p.TryAcquire() {
		return Counts{}, ErrIngestAlreadyRunning
	}
	defer p.Release()

	// batchID[:10] is "YYYY-MM-DD" since RFC3339 begins with the date.
	batchID := time.Now().Format(time.RFC3339)

	if err := db.InitDB(p.DB); err != nil {
		return Counts{}, fmt.Errorf("ingest: InitDB: %w", err)
	}
	p.sweepPartials()

	// Asked before importing: afterwards the new photos themselves are ahead
	// of the last backup, which says nothing about earlier runs.
	backupPath := p.getBackupPath()
	pending := backupPath != "" && p.backupPending(backupPath)

	// Collect supported files; sort for deterministic order matching Python's
	// sorted(rglob(...)).
	var files []string
	dupDir := filepath.Join(p.InboxPath, config.DuplicatesDirName)
	failedDir := filepath.Join(p.InboxPath, config.FailedDirName)
	err := filepath.WalkDir(p.InboxPath, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			// Parked duplicates and quarantined failures must not be
			// re-scanned on every run.
			if path == dupDir || path == failedDir {
				return filepath.SkipDir
			}
			return nil
		}
		if config.IsImportable(filepath.Ext(path)) {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		return Counts{}, fmt.Errorf("ingest: walk inbox: %w", err)
	}
	sort.Strings(files)

	total := len(files)
	var counts Counts
	if total > 0 {
		p.Activity.Start(activity.PhaseImporting, "", total)
	}
	defer p.Activity.Idle()
	for i, f := range files {
		p.Logger.Log(logging.PrefixIngest,
			fmt.Sprintf("copying [%05d/%05d] %s", i+1, total, filepath.Base(f)))
		p.Activity.Step(i, filepath.Base(f))
		switch result, _ := p.ImportFile(f, batchID); result {
		case ResultImported:
			counts.Imported++
			p.clearFailCount(f) // earlier transient failures are forgiven
		case ResultSkipped:
			counts.Skipped++
			p.clearFailCount(f)
		case ResultFailed:
			counts.Failed++
		}
	}

	p.Logger.Log(logging.PrefixIngest,
		fmt.Sprintf("Done: %d imported, %d skipped, %d failed",
			counts.Imported, counts.Skipped, counts.Failed))

	if p.XMPSync {
		p.commitAndPush(batchID, counts.Imported)
	}

	// Backup: runs when something was imported, or when an earlier backup
	// is still outstanding (failed, interrupted, drive was unplugged, or the
	// destination changed) — so a failed backup is retried by the next ingest instead of
	// waiting for new photos. Deliberately independent of the git
	// commit/push block above — git only tracks XMP sidecars; the photo
	// bytes are safe in originals/ as soon as the import loop finishes,
	// regardless of AC power or push outcome.
	if backupPath != "" {
		if counts.Imported > 0 || pending {
			// With nothing left over from before, this run copies exactly
			// what was just imported, so progress has a total. After a
			// missed backup only rclone finds out how much is left.
			expected := counts.Imported
			if pending {
				expected = 0
			}
			p.runBackup(backupPath, expected)
		}
	}

	return counts, nil
}

// commitAndPush commits the run's XMP sidecars in originals/ and pushes when
// on AC power. XMP sync only; errors are logged, never fatal to the run.
func (p *Pipeline) commitAndPush(batchID string, imported int) {
	msg := fmt.Sprintf("ingest: %s (%d photos)", batchID[:10], imported)
	committed, err := gitops.Commit(p.GitPath, p.OriginalsPath, msg)
	if err != nil {
		p.Logger.Log(logging.PrefixGit, fmt.Sprintf("commit error: %v", err))
		return
	}
	if !committed {
		return
	}
	p.Logger.Log(logging.PrefixGit, fmt.Sprintf("commit: %s", msg))
	onAC, err := gitops.IsOnACPower(p.PmsetPath)
	if err != nil {
		p.Logger.Log(logging.PrefixGit, fmt.Sprintf("pmset error: %v", err))
		return
	}
	pushed, err := gitops.Push(p.GitPath, p.OriginalsPath, onAC)
	if err != nil {
		p.Logger.Log(logging.PrefixGit, fmt.Sprintf("push error: %v", err))
	} else if pushed {
		p.Logger.Log(logging.PrefixGit, "pushed to remote")
	}
}

// RunBackup copies originals/ to the configured backup drive now, without
// importing anything — the "Retry Backup" action. It shares RunIngest's
// running flag so a backup never overlaps an import (both write the same
// tree and the backup would otherwise copy half-imported days).
func (p *Pipeline) RunBackup() (db.BackupRun, error) {
	if p.Paused() {
		return db.BackupRun{}, ErrIngestPaused
	}
	backupPath := p.getBackupPath()
	if backupPath == "" {
		return db.BackupRun{}, ErrBackupNotConfigured
	}
	if !p.TryAcquire() {
		return db.BackupRun{}, ErrIngestAlreadyRunning
	}
	defer p.Release()
	if err := db.InitDB(p.DB); err != nil {
		return db.BackupRun{}, fmt.Errorf("backup: InitDB: %w", err)
	}
	p.sweepPartials()
	return p.runBackup(backupPath, 0), nil
}

// BackupPending reports, for the status command, whether the library may
// not be fully on the configured backup drive. False when backup is not
// configured, and false on a fresh install with an empty library (nothing
// to back up yet is not a warning).
func (p *Pipeline) BackupPending() bool {
	backupPath := p.getBackupPath()
	if backupPath == "" {
		return false
	}
	last, err := db.LastBackupRun(p.DB)
	if err != nil || last == nil {
		n, cerr := db.PhotoCount(p.DB)
		return err == nil && cerr == nil && n > 0
	}
	return p.behind(*last, backupPath)
}

// behind reports whether the library may hold photos that last did not copy
// to backupPath: it failed, went elsewhere, or a photo was imported after it
// started. The last case is a daemon killed between importing and finishing
// the backup — a killed backup leaves no backup_runs row of its own.
//
// Timestamps have one-second resolution. An import in the very second the last
// backup started counts as covered, since that is what every normal run looks
// like. Import times in the future (the clock was wrong once) are ignored
// rather than leaving the backup pending until that date.
func (p *Pipeline) behind(last db.BackupRun, backupPath string) bool {
	if last.Outcome != db.BackupOK || last.Destination != backupPath {
		return true
	}
	newest, err := db.LastImport(p.DB)
	if err != nil {
		return false
	}
	imported, err1 := time.Parse(time.RFC3339, newest)
	started, err2 := time.Parse(time.RFC3339, last.StartedAt)
	return err1 == nil && err2 == nil && imported.After(started) && !imported.After(time.Now())
}

// backupPending reports whether the library may not be fully on the backup
// drive at backupPath: no backup has ever been recorded, or behind says so.
func (p *Pipeline) backupPending(backupPath string) bool {
	last, err := db.LastBackupRun(p.DB)
	if err != nil {
		p.Logger.Log(logging.PrefixBackup, fmt.Sprintf("WARN could not read backup history: %v", err))
		return false
	}
	return last == nil || p.behind(*last, backupPath)
}

// maxLoggedBackupFailures caps how many individual failed files a backup
// failure lists in the log; the count is always logged in full.
const maxLoggedBackupFailures = 10

// runBackup performs one backup attempt, logs it, and records it in
// backup_runs so the status command and menu bar can report the outcome.
// expected is how many files it should copy, for live progress; 0 = unknown.
// Caller holds the running flag.
func (p *Pipeline) runBackup(backupPath string, expected int) (run db.BackupRun) {
	run = db.BackupRun{
		StartedAt:   time.Now().UTC().Format(time.RFC3339),
		Destination: backupPath,
	}
	defer func() {
		run.FinishedAt = time.Now().UTC().Format(time.RFC3339)
		if err := db.InsertBackupRun(p.DB, run); err != nil {
			p.Logger.Log(logging.PrefixBackup, fmt.Sprintf("WARN could not record backup run: %v", err))
		}
		// rclone ran against a mounted drive. Also after a partial failure:
		// one photo that never copies must not leave the catalog without a
		// backup. Last, so the snapshot includes the row above.
		if run.Outcome == db.BackupOK || run.Outcome == db.BackupFailed {
			run.CatalogError = p.snapshotCatalog(backupPath)
			if err := db.SetCatalogError(p.DB, run.CatalogError); err != nil {
				p.Logger.Log(logging.PrefixBackup, fmt.Sprintf("WARN could not record catalog snapshot: %v", err))
			}
		}
	}()

	if p.RclonePath == "" {
		// rclone was not found at startup — a configured backup path cannot be
		// synced. Say so explicitly instead of invoking exec.Command("").
		run.Outcome = db.BackupRcloneMissing
		run.Error = "rclone is not installed — run: brew install rclone"
		p.Logger.Log(logging.PrefixBackup, "backup skipped: rclone not installed")
		return run
	}

	p.Logger.Log(logging.PrefixBackup, fmt.Sprintf("syncing originals to %s", backupPath))
	p.Activity.Start(activity.PhaseBackingUp, "", expected)
	defer p.Activity.Idle()
	logSyncProgress := func(filename string, n int) {
		p.Activity.Step(n, filename)
		p.Logger.Log(logging.PrefixBackup,
			fmt.Sprintf("syncing [%05d] %s → %s", n, filename, backupPath))
	}
	res, err := backup.SyncDetailed(p.RclonePath, p.OriginalsPath, backupPath, logSyncProgress)
	if res == nil && err == nil {
		run.Outcome = db.BackupDriveMissing
		run.Error = "Backup drive is not connected"
		p.Logger.Log(logging.PrefixBackup, "backup drive not found, skipped — will retry on next ingest")
		return run
	}
	var kept []string
	if res != nil {
		run.FilesCopied = res.Copied
		kept = res.KeptObjects()
		run.FilesKept = len(kept)
		run.FilesFailed = len(res.WithoutKept().FailedObjects())
		var exit *exec.ExitError
		if res.OnlyKept() && !(errors.As(err, &exit) && !exit.Exited()) {
			// Not when rclone was killed (Exited is false): then it never got
			// to the rest of the library. Otherwise rclone exits non-zero for --immutable conflicts, but the
			// backup did its job: every new file is there and the earlier
			// versions were protected.
			err = nil
		}
	}
	p.logKept(kept)
	if res != nil {
		if n := res.TimestampOnly(); n > 0 {
			p.Logger.Log(logging.PrefixBackup, fmt.Sprintf(
				"%d file(s) differ from the backup only in date — rclone re-read them in full, which slows the backup", n))
		}
	}
	if err != nil || run.FilesFailed > 0 {
		var r rclonerun.Result
		if res != nil {
			r = res.WithoutKept()
		}
		run.Outcome = db.BackupFailed
		run.Error = rclonerun.Explain(r, err)
		p.Logger.Log(logging.PrefixBackup, fmt.Sprintf("FAILED: %s (%d copied, %d failed)",
			run.Error, run.FilesCopied, run.FilesFailed))
		for i, obj := range r.FailedObjects() {
			if i == maxLoggedBackupFailures {
				p.Logger.Log(logging.PrefixBackup,
					fmt.Sprintf("  … and %d more", run.FilesFailed-maxLoggedBackupFailures))
				break
			}
			p.Logger.Log(logging.PrefixBackup, "  not backed up: "+obj)
		}
		if err != nil {
			// The raw error keeps rclone's stderr for debugging.
			p.Logger.Log(logging.PrefixBackup, fmt.Sprintf("sync error: %v", err))
		}
		return run
	}
	run.Outcome = db.BackupOK
	if err := db.ForgetMissingCopies(p.DB, backup.DestDir(backupPath)); err != nil {
		p.Logger.Log(logging.PrefixBackup, fmt.Sprintf("WARN library check results: %v", err))
	}
	p.Logger.Log(logging.PrefixBackup,
		fmt.Sprintf("synced %d new files to %s", run.FilesCopied, backupPath))
	return run
}

// logKept reports library files the backup refused to overwrite because
// they changed after being backed up (--immutable). Usually an app saved
// metadata into the file; the backup still holds the camera original.
func (p *Pipeline) logKept(kept []string) {
	if len(kept) == 0 {
		return
	}
	p.Logger.Log(logging.PrefixBackup, fmt.Sprintf(
		"WARN %d library file(s) changed since they were backed up — the backup kept the originals:", len(kept)))
	for i, obj := range kept {
		if i == maxLoggedBackupFailures {
			p.Logger.Log(logging.PrefixBackup, fmt.Sprintf("  … and %d more", len(kept)-maxLoggedBackupFailures))
			break
		}
		p.Logger.Log(logging.PrefixBackup, "  changed in library: "+obj)
	}
}

func quickHashOrEmpty(path string) string {
	h, err := hasher.QuickHash(path)
	if err != nil {
		return ""
	}
	return h
}

// copyData and removeFile are the two file operations the crash tests must stop
// part-way through (crash_test.go kills the process inside them). They are
// variables only for that: nothing outside a _test.go file can reassign them.
var (
	copyData   = io.Copy
	removeFile = os.Remove
)

// copyFile copies src to dst so that dst is only ever absent or complete: the
// bytes go to a temporary name in the same folder (config.PartialName), are
// synced, and only then renamed. The folder is synced after the rename, so
// once copyFile returns the caller may delete src even if power is lost next.
// beforeRename, if not nil, runs just before dst appears.
func copyFile(src, dst string, beforeRename func()) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	dir := filepath.Dir(dst)
	tmp := filepath.Join(dir, config.PartialName(filepath.Base(dst)))
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			out.Close()
			os.Remove(tmp) //nolint:errcheck — sweepPartials gets it after a restart
		}
	}()

	if _, err = copyData(out, in); err != nil {
		return err
	}
	if err = out.Sync(); err != nil {
		return err
	}
	if err = out.Close(); err != nil {
		return err
	}
	if beforeRename != nil {
		beforeRename()
	}
	if err = os.Rename(tmp, dst); err != nil {
		return err
	}
	return syncDir(dir)
}

// mkdirAllSync is os.MkdirAll that also syncs the folders it added an entry
// to, up to root, so a new day's folder survives power loss with its photos.
func mkdirAllSync(dir, root string) error {
	if _, err := os.Stat(dir); err == nil {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for dir != root && dir != filepath.Dir(dir) {
		dir = filepath.Dir(dir)
		if err := syncDir(dir); err != nil {
			return err
		}
	}
	return nil
}

// syncDir flushes a folder's entries (new files, renames) to disk. Some
// network and non-Apple filesystems can't sync a folder; that is not a reason
// to refuse the import.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	err = d.Sync()
	if errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.ENOTTY) {
		return nil
	}
	return err
}

// sweepPartials deletes unfinished copies a killed process left in originals/.
// Only regular files whose whole name is one copyFile makes up are touched
// (config.IsPartialName); each is a copy of a file still in inbox/. Runs once
// per process, while holding the running flag, so no copy is in progress.
func (p *Pipeline) sweepPartials() {
	if p.swept {
		return
	}
	complete := true
	filepath.WalkDir(p.OriginalsPath, func(path string, d fs.DirEntry, err error) error { //nolint:errcheck
		if err != nil {
			complete = false
			return nil
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if !d.Type().IsRegular() || !config.IsPartialName(d.Name()) {
			return nil
		}
		if err := os.Remove(path); err != nil {
			complete = false
			p.Logger.Log(logging.PrefixIngest, fmt.Sprintf("WARN could not remove unfinished copy %s: %v", path, err))
			return nil
		}
		p.Logger.Log(logging.PrefixIngest, "removed unfinished copy from an interrupted import: "+d.Name())
		return nil
	})
	p.swept = complete
}
