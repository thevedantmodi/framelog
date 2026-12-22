// Package crashlog looks after the file launchd captures the daemon's stdout
// and stderr in, so that it holds the output of the last crash and nothing
// else (PROTOCOL.md §8).
//
// The menu bar app shows crash.log's content as the reason the core is down.
// A crash that has been recovered from must therefore leave the file, or it
// would be shown as the reason for every later stop.
package crashlog

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/thevedantmodi/framelog/core/logging"
)

// maxPrevious bounds the previous-crashes file: a crash loop adds to it every
// ten seconds. The oldest crashes go first; the newest is always kept whole.
const maxPrevious = 1 << 20

// headerPrefix starts the line that introduces each crash in the previous file.
const headerPrefix = "=== framelogd crash output, last written "

// Log is the crash log of a daemon started by launchd.
type Log struct {
	path     string
	previous string
}

// Attach returns the crash log at path if f (the process's stdout or stderr)
// is that file, or nil if it is not: a daemon run by hand must leave the
// launchd job's crash log alone. It compares the open file itself, so it
// depends on neither the environment nor the content of the plist. Output
// moved out of the way goes to previous.
func Attach(f *os.File, path, previous string) *Log {
	open, err := f.Stat()
	if err != nil {
		return nil
	}
	named, err := os.Stat(path)
	if err != nil || !os.SameFile(open, named) {
		return nil
	}
	return &Log{path: path, previous: previous}
}

// SetAside empties the crash log, first adding any crash output in it to the
// previous-crashes file. moved reports whether there was any. Ordinary log
// lines are dropped: versions up to 0.22.0 echoed them here, and framelog.log
// has them. If the output cannot be saved the crash log is left as it is.
//
// The file is emptied in place, not renamed, because launchd's descriptors
// follow the file and not its name: after a rename a panic in this process
// would land in the renamed file. launchd opens it with O_APPEND, so the next
// write after truncation starts at the beginning.
//
// A nil Log does nothing.
func (l *Log) SetAside() (moved bool, err error) {
	if l == nil {
		return false, nil
	}
	info, err := os.Stat(l.path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("crashlog: %w", err)
	}
	if info.Size() == 0 {
		return false, nil
	}
	content, err := os.ReadFile(l.path)
	if err != nil {
		return false, fmt.Errorf("crashlog: %w", err)
	}

	if crash := crashOutput(content); len(crash) > 0 {
		header := headerPrefix + info.ModTime().Format("2006-01-02 15:04:05") + " ===\n"
		if err := l.addPrevious(append([]byte(header), crash...)); err != nil {
			return false, err
		}
		moved = true
	}

	// Another goroutine may have started to panic since the read. Its output
	// matters more than a tidy file.
	if now, err := os.Stat(l.path); err != nil || now.Size() != int64(len(content)) {
		return moved, err
	}
	if err := os.Truncate(l.path, 0); err != nil {
		return moved, fmt.Errorf("crashlog: %w", err)
	}
	return moved, nil
}

// crashOutput returns content without ordinary log lines, or nil if nothing
// but blank lines is left. Anything not exactly in the log format is kept.
func crashOutput(content []byte) []byte {
	var out []byte
	for _, line := range bytes.SplitAfter(content, []byte("\n")) {
		if !logging.IsLine(line) {
			out = append(out, line...)
		}
	}
	if len(bytes.TrimSpace(out)) == 0 {
		return nil
	}
	if out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	return out
}

// addPrevious appends entry to the previous-crashes file, dropping the oldest
// entries beyond maxPrevious. It replaces the file atomically, so dying
// halfway cannot lose what was already saved.
func (l *Log) addPrevious(entry []byte) error {
	old, err := os.ReadFile(l.previous)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("crashlog: %w", err)
	}
	for len(old) > 0 && len(old)+len(entry) > maxPrevious {
		next := bytes.Index(old, []byte("\n"+headerPrefix))
		if next < 0 {
			old = nil
			break
		}
		old = old[next+1:]
	}

	tmp, err := os.CreateTemp(filepath.Dir(l.previous), ".crash-*")
	if err != nil {
		return fmt.Errorf("crashlog: %w", err)
	}
	defer os.Remove(tmp.Name()) // fails harmlessly once renamed
	_, err = tmp.Write(append(old, entry...))
	if err == nil {
		err = tmp.Chmod(0o644)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), l.previous)
	}
	if err != nil {
		return fmt.Errorf("crashlog: save previous crash: %w", err)
	}
	return nil
}
