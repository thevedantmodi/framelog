// Package rclonerun runs `rclone copy` and streams its --use-json-log output
// so callers can report per-file progress instead of blocking until the
// whole invocation completes. It is shared by core/sdcard (DCIM → inbox) and
// core/backup (originals → backup drive) — both shell out to rclone and both
// need the same JSON-log parsing, so the logic lives here once instead of
// being duplicated per caller.
package rclonerun

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
)

// logEntry is one line of rclone's --use-json-log output.
type logEntry struct {
	Level  string `json:"level"`
	Msg    string `json:"msg"`
	Object string `json:"object"`
}

// FileError is one per-file failure rclone reported at "error" level.
type FileError struct {
	Object string // path relative to the copy source, as rclone logs it
	Msg    string
}

// Result is everything Run learned from one rclone invocation.
type Result struct {
	Copied int
	// Errors lists per-file failures in the order rclone reported them.
	// rclone retries a failing transfer (default --retries 3), so one bad
	// file can appear more than once; callers wanting a count of distinct
	// files should use FailedObjects.
	Errors []FileError
}

// immutableMsg is rclone's error for --immutable when a file already on the
// destination differs from the source: the destination copy was kept.
const immutableMsg = "immutable file modified"

// sameContentMsg is logged under --immutable when source and destination
// have the same size and hash but different modification times: rclone may
// not fix the time, so it also reports the file as "immutable file modified".
// The content is identical, so such a file is neither kept nor failed.
const sameContentMsg = "Timestamp mismatch between immutable objects"

// sameContent returns the objects rclone found byte-identical but for their
// modification time.
func (r Result) sameContent() map[string]bool {
	out := make(map[string]bool)
	for _, e := range r.Errors {
		if e.Object != "" && strings.Contains(e.Msg, sameContentMsg) {
			out[e.Object] = true
		}
	}
	return out
}

// TimestampOnly counts the files that matched the destination except for
// their modification time. They are harmless, but rclone had to read both
// copies in full to find out, so a large count explains a slow backup.
func (r Result) TimestampOnly() int { return len(r.sameContent()) }

// isImmutable reports whether e is an --immutable conflict (content kept or
// timestamp-only) rather than a real failure.
func isImmutable(e FileError) bool {
	return strings.Contains(e.Msg, immutableMsg) || strings.Contains(e.Msg, sameContentMsg)
}

// KeptObjects returns the distinct objects rclone refused to overwrite under
// --immutable because the source's content changed since it was first
// copied. These are not failures: the destination still holds the earlier
// version. Files differing only in modification time are not included.
func (r Result) KeptObjects() []string {
	same := r.sameContent()
	seen := make(map[string]bool)
	var out []string
	for _, e := range r.Errors {
		if e.Object == "" || seen[e.Object] || same[e.Object] || !strings.Contains(e.Msg, immutableMsg) {
			continue
		}
		seen[e.Object] = true
		out = append(out, e.Object)
	}
	return out
}

// OnlyKept reports whether every per-file error is an --immutable conflict
// (so a non-zero rclone exit means "kept originals" or "timestamps only",
// not "failed"). Summary lines without an object are ignored.
func (r Result) OnlyKept() bool {
	any := false
	for _, e := range r.Errors {
		if e.Object == "" {
			continue
		}
		if !isImmutable(e) {
			return false
		}
		any = true
	}
	return any
}

// WithoutKept returns r with the --immutable conflicts removed, leaving only
// real failures for FailedObjects and Explain.
func (r Result) WithoutKept() Result {
	out := Result{Copied: r.Copied}
	for _, e := range r.Errors {
		if !isImmutable(e) {
			out.Errors = append(out.Errors, e)
		}
	}
	return out
}

// FailedObjects returns the distinct objects that had at least one error,
// in first-seen order. Errors without an object (e.g. "Attempt 1/3 failed
// with 2 errors") are summary lines and are left out.
func (r Result) FailedObjects() []string {
	seen := make(map[string]bool)
	var out []string
	for _, e := range r.Errors {
		if e.Object == "" || seen[e.Object] {
			continue
		}
		seen[e.Object] = true
		out = append(out, e.Object)
	}
	return out
}

// NoInplace makes rclone write each file as "<name>.<hash>.partial" and rename
// it when complete, so a killed rclone never leaves a half-written file under
// its real name. That is rclone's default, but RCLONE_INPLACE can turn it off,
// and rclone before 1.63 can't do it at all. Such an rclone rejects the flag,
// which is intended: with --immutable, a truncated file on the backup would
// stay there for good.
const NoInplace = "--inplace=false"

// Copy runs `rclonePath args...`, appending --use-json-log and -v so the
// per-file progress parsing below has output to work with. args should
// already contain "copy", the source and destination, and any filter flags
// (--include, --ignore-existing, etc.) the caller needs.
//
// onCopy, if non-nil, is invoked after each file rclone reports copied, with
// the file's base name and the running copied-so-far count. Returns the
// final count and an error wrapping rclone's stderr output on non-zero exit.
func Copy(rclonePath string, args []string, onCopy func(filename string, n int)) (int, error) {
	res, err := Run(rclonePath, args, onCopy)
	return res.Copied, err
}

// Run is Copy with the full Result: the copied count plus every per-file
// error rclone logged. Callers that report failures to the user (backup,
// card copy) use this so they can say *which* files failed and why instead
// of only "exit status 1".
func Run(rclonePath string, args []string, onCopy func(filename string, n int)) (Result, error) {
	args = append(args, NoInplace, "--use-json-log", "-v")

	var res Result
	cmd := exec.Command(rclonePath, args...)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return res, fmt.Errorf("rclone copy: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return res, fmt.Errorf("rclone copy: %w", err)
	}

	var stderrBuf bytes.Buffer
	scanner := bufio.NewScanner(stderr)
	for scanner.Scan() {
		line := scanner.Bytes()
		stderrBuf.Write(line)
		stderrBuf.WriteByte('\n')

		var entry logEntry
		if err := json.Unmarshal(line, &entry); err != nil {
			continue // non-JSON noise line
		}
		// "Copied (new)" for a normal transfer, "Copied (server-side copy)"
		// when src/dst share a filesystem and rclone uses a reflink/clonefile
		// instead — match both, but not "Copied (replaced existing)" since
		// that isn't a fresh copy.
		if entry.Level == "error" || entry.Level == "critical" {
			res.Errors = append(res.Errors, FileError{Object: entry.Object, Msg: entry.Msg})
			continue
		}
		if strings.HasPrefix(entry.Msg, "Copied (") && !strings.Contains(entry.Msg, "replaced existing") {
			res.Copied++
			if onCopy != nil {
				onCopy(filepath.Base(entry.Object), res.Copied)
			}
		}
	}

	if err := cmd.Wait(); err != nil {
		return res, fmt.Errorf("rclone copy: %w; stderr: %s",
			err, bytes.TrimSpace(stderrBuf.Bytes()))
	}
	return res, nil
}

// Explain turns an rclone failure into one sentence a photographer can act
// on. rclone's raw stderr is a wall of JSON; the menu bar and the card
// report need "Backup drive is full", not "exit status 1". Matching is on
// the OS error strings Go's os package produces on macOS, which rclone
// passes through verbatim. Unknown failures fall back to the first per-file
// error message (or the raw error), trimmed to something that fits a menu.
func Explain(res Result, err error) string {
	if err == nil && len(res.Errors) == 0 {
		return ""
	}
	var hay strings.Builder
	if err != nil {
		hay.WriteString(err.Error())
	}
	for _, e := range res.Errors {
		hay.WriteString("\n")
		hay.WriteString(e.Msg)
	}
	text := strings.ToLower(hay.String())

	switch {
	case strings.Contains(text, "unknown flag"):
		return "rclone is too old — run: brew upgrade rclone"
	case strings.Contains(text, "no space left on device"):
		return "Backup drive is full"
	case strings.Contains(text, "read-only file system"):
		return "Drive is read-only (NTFS-formatted drives are read-only on macOS)"
	case strings.Contains(text, "operation not permitted"), strings.Contains(text, "permission denied"):
		return "Permission denied — grant framelogd Full Disk Access in System Settings › Privacy & Security"
	case strings.Contains(text, "input/output error"):
		return "Drive I/O error — the drive may be failing or was unplugged mid-copy"
	case strings.Contains(text, "no such file or directory"), strings.Contains(text, "directory not found"):
		return "Drive disappeared during the copy — was it ejected?"
	case strings.Contains(text, "file name too long"):
		return "A file name is too long for the destination drive's format"
	}

	msg := ""
	if len(res.Errors) > 0 {
		msg = res.Errors[0].Msg
		if o := res.Errors[0].Object; o != "" {
			msg = o + ": " + msg
		}
	} else if err != nil {
		msg = err.Error()
	}
	if i := strings.IndexByte(msg, '\n'); i >= 0 {
		msg = msg[:i]
	}
	const max = 160
	if len(msg) > max {
		msg = msg[:max] + "…"
	}
	return msg
}
