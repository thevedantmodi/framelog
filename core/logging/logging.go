// Package logging provides the single structured logger used across all core
// goroutines. Format is frozen in PROTOCOL.md §5:
//
//	2006-01-02 15:04:05 [PREFIX] message
//
// One Logger instance is shared across the process. All writes are serialised
// with a mutex (Phase 2 runs ingest, XMP watcher, and outgest watcher
// concurrently) and each write is followed by an fsync so a crash immediately
// after a Log call cannot lose that line. This is the gap the Python version
// had: ingest.py used bare print() while outgest.py used log() without
// flush=True, so lines could be lost on abnormal exit.
package logging

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Prefix is the bracketed tag that identifies which pipeline stage emitted a
// log line. The set is closed — adding a new value means updating PROTOCOL.md
// §5 in the same commit, not inventing an ad hoc string.
type Prefix string

const (
	PrefixIngest  Prefix = "INGEST"
	PrefixOutgest Prefix = "OUTGEST"
	PrefixXMP     Prefix = "XMP"
	PrefixBackup  Prefix = "BACKUP"
	PrefixGit     Prefix = "GIT"
	PrefixCore    Prefix = "CORE"
	PrefixUpload  Prefix = "UPLOAD"
)

// timestampFormat matches the PROTOCOL.md §5 example exactly.
const timestampFormat = "2006-01-02 15:04:05"

// linePattern matches the start of a line written by Log. The prefix set is
// spelled out so text that merely resembles a log line does not match.
var linePattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2} \[(?:INGEST|OUTGEST|XMP|BACKUP|GIT|CORE)\] `)

// IsLine reports whether line was written by Log, as opposed to a panic or
// other output that bypassed the logger.
func IsLine(line []byte) bool { return linePattern.Match(line) }

// Logger writes timestamped, prefixed lines to a file and to stdout. All
// methods are safe for concurrent use.
type Logger struct {
	mu   sync.Mutex
	file *os.File
	// echo receives a copy of every line; os.Stdout unless SetEcho changed
	// it. nil means file only.
	echo io.Writer
}

// New opens path in append+create mode and returns a Logger backed by that
// file. The caller must call Close when done. Path is taken as a parameter
// (never read from config.LogFile directly) to match the pattern established
// by db.Open and every other leaf package: the caller injects the path.
func New(path string) (*Logger, error) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, fmt.Errorf("logging.New: %w", err)
	}
	return &Logger{file: f, echo: os.Stdout}, nil
}

// Log writes one line — "TIMESTAMP [PREFIX] message\n" — to both the echo (see
// SetEcho) and the backing file, then calls Sync on the file. The Sync ensures the line is
// on disk before Log returns; without it a crash could silently drop the line
// even though the write syscall succeeded (the line would still be in the OS
// page cache).
func (l *Logger) Log(prefix Prefix, message string) {
	// Collapse embedded newlines so multi-line subprocess errors (e.g. git's
	// "Another git process is running" advisory) stay on one line and remain
	// parseable per PROTOCOL.md §5.
	message = strings.ReplaceAll(message, "\n", " ")
	line := fmt.Sprintf("%s [%s] %s\n", time.Now().Format(timestampFormat), prefix, message)

	l.mu.Lock()
	defer l.mu.Unlock()

	// Echo first so the line is visible even if the file write
	// fails; ignore the error — echo failure is not actionable here.
	if l.echo != nil {
		io.WriteString(l.echo, line) //nolint:errcheck
	}

	if _, err := fmt.Fprint(l.file, line); err != nil {
		// Log to stderr so we don't silently swallow the failure, but don't
		// panic — a logging failure should not crash the pipeline.
		fmt.Fprintf(os.Stderr, "logging: write failed: %v\n", err)
		return
	}
	if err := l.file.Sync(); err != nil {
		fmt.Fprintf(os.Stderr, "logging: sync failed: %v\n", err)
	}
}

// SetEcho changes where lines are echoed besides the log file (default
// os.Stdout); nil echoes nowhere. The daemon turns the echo off under launchd,
// where stdout is the crash log; the simulator uses it to keep its own
// narration readable.
func (l *Logger) SetEcho(w io.Writer) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.echo = w
}

// Close flushes and closes the backing file. Safe to call exactly once.
func (l *Logger) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.file.Sync(); err != nil {
		return fmt.Errorf("logging.Close sync: %w", err)
	}
	return l.file.Close()
}
