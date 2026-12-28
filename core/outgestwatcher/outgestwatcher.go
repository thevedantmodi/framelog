// Package outgestwatcher watches processed/ for new Lightroom exports and
// triggers RunOutgest after a debounce window. It is the deliberate inverse of
// xmpwatcher in one important respect: it watches only the top-level
// ProcessedPath directory and never adds subdirectories to its watch list.
// That single-directory-only design preserves RunOutgest's non-recursive
// invariant — a YYYY/MM folder created by a prior outgest run appearing as a
// Create event is explicitly ignored rather than watched, preventing already-
// organized files from being re-scanned.
package outgestwatcher

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/thevedantmodi/framelog/core/config"
	"github.com/thevedantmodi/framelog/core/logging"
	"github.com/thevedantmodi/framelog/core/outgest"
)

// Watcher watches ProcessedPath for new Lightroom exports and debounces bursts
// into a single RunOutgest call.
type Watcher struct {
	ProcessedPath string
	Outgest       outgest.Runner
	Logger        *logging.Logger
	// DebounceDuration controls how long to wait after the last event before
	// calling RunOutgest. Production code sets this from config.DebounceSeconds.
	// Tests override to e.g. 50ms to avoid real delays.
	DebounceDuration time.Duration

	mu    sync.Mutex
	timer *time.Timer
	fw    *fsnotify.Watcher
	seq   uint64 // incremented by scheduleRun; runOnce skips if stale
}

// Stop closes the underlying fsnotify watcher, causing Run to return nil.
// Safe to call from another goroutine; no-op before Run is called.
func (w *Watcher) Stop() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.fw != nil {
		w.fw.Close()
	}
}

// Run watches ProcessedPath and blocks until Stop is called or an error occurs.
// Only ProcessedPath itself is watched — no subdirectories are ever added,
// neither during startup nor in response to later Create events. This is the
// key difference from xmpwatcher: directory-create events (YYYY/MM folders
// created by outgest or Lightroom) are silently ignored, not recursed into.
func (w *Watcher) Run() error {
	fw, err := fsnotify.NewWatcher()
	if err != nil {
		return fmt.Errorf("outgestwatcher: fsnotify: %w", err)
	}

	w.mu.Lock()
	w.fw = fw
	w.mu.Unlock()

	defer func() {
		w.mu.Lock()
		w.fw = nil
		w.mu.Unlock()
		fw.Close()
	}()

	if err := fw.Add(w.ProcessedPath); err != nil {
		return fmt.Errorf("outgestwatcher: watch %s: %w", w.ProcessedPath, err)
	}

	// The export folders are watched too, never anything inside them.
	for _, dir := range config.ExportDirs {
		path := filepath.Join(w.ProcessedPath, dir)
		if err := fw.Add(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("outgestwatcher: watch %s: %w", path, err)
		}
	}

	for {
		select {
		case event, ok := <-fw.Events:
			if !ok {
				return nil
			}
			w.handleEvent(event)
		case err, ok := <-fw.Errors:
			if !ok {
				return nil
			}
			w.Logger.Log(logging.PrefixOutgest,
				fmt.Sprintf("fsnotify error: %v", err))
		}
	}
}

// handleEvent processes one fsnotify event. Directories are ignored entirely —
// no Add(), no debounce trigger. Only Create/Write events on files whose
// extension passes config.IsOutgestExtension reach scheduleRun — the same set
// RunOutgest filters on, so the watcher never schedules a run that would find
// nothing to do.
func (w *Watcher) handleEvent(event fsnotify.Event) {
	path := event.Name

	// A YYYY/MM directory created by outgest or Lightroom fires a Create event
	// here. Explicitly skip it — do not add it to the watcher, and do not treat
	// its creation as a signal to run outgest (it doesn't contain new exports).
	// The exception is an export folder made after startup.
	fi, err := os.Stat(path)
	if err == nil && fi.IsDir() {
		if event.Op&fsnotify.Create != 0 && w.exportDir(path) != "" {
			w.watchExportDir(path)
		}
		return
	}

	if event.Op&(fsnotify.Create|fsnotify.Write) != 0 {
		ext := strings.ToLower(filepath.Ext(path))
		if config.IsExportIn(w.exportDir(filepath.Dir(path)), ext) {
			w.scheduleRun()
		}
	}
}

// exportDir is the name of the export folder at path, or "" if it isn't one.
func (w *Watcher) exportDir(path string) string {
	for _, dir := range config.ExportDirs {
		if path == filepath.Join(w.ProcessedPath, dir) {
			return dir
		}
	}
	return ""
}

// watchExportDir adds a new export folder, and runs outgest in case files
// landed in it before the watch did.
func (w *Watcher) watchExportDir(path string) {
	w.mu.Lock()
	fw := w.fw
	w.mu.Unlock()
	if fw == nil {
		return
	}
	if err := fw.Add(path); err != nil {
		w.Logger.Log(logging.PrefixOutgest, fmt.Sprintf("watch %s: %v", path, err))
		return
	}
	w.scheduleRun()
}

// scheduleRun restarts the debounce timer. Unlike xmpwatcher there is no need
// to accumulate which specific files changed — RunOutgest's own top-level
// ReadDir already covers every eligible file in ProcessedPath on each call.
//
// A sequence number is incremented on every call. The timer closure captures
// the current sequence so that a stale goroutine (created before a later
// scheduleRun superseded it) detects the mismatch and exits without running
// RunOutgest. This prevents the double-fire race: if time.Timer.Stop returns
// false (the timer already fired), creating a second timer would cause two
// concurrent runOnce goroutines; the sequence check makes the older one a no-op.
func (w *Watcher) scheduleRun() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.timer != nil {
		w.timer.Stop()
	}
	w.seq++
	seq := w.seq
	w.timer = time.AfterFunc(w.DebounceDuration, func() { w.runOnce(seq) })
}

// runOnce calls RunOutgest once if seq matches the current sequence number.
// ErrOutgestAlreadyRunning is an expected outcome under load and is logged
// without treating it as a watcher failure.
func (w *Watcher) runOnce(seq uint64) {
	w.mu.Lock()
	stale := w.seq != seq
	w.mu.Unlock()
	if stale {
		return
	}

	_, err := w.Outgest.RunOutgest()
	if err == nil {
		return
	}
	if errors.Is(err, outgest.ErrOutgestAlreadyRunning) {
		w.Logger.Log(logging.PrefixOutgest, "skipped: outgest already running")
		return
	}
	if errors.Is(err, outgest.ErrOutgestPaused) {
		w.Logger.Log(logging.PrefixOutgest, "skipped: outgest paused")
		return
	}
	w.Logger.Log(logging.PrefixOutgest, fmt.Sprintf("RunOutgest error: %v", err))
}
