package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thevedantmodi/framelog/core/config"
	"github.com/thevedantmodi/framelog/core/crashlog"
	"github.com/thevedantmodi/framelog/core/db"
	"github.com/thevedantmodi/framelog/core/ingest"
	"github.com/thevedantmodi/framelog/core/ipc"
	"github.com/thevedantmodi/framelog/core/logging"
	"github.com/thevedantmodi/framelog/core/outgest"
	"github.com/thevedantmodi/framelog/core/outgestwatcher"
)

// These tests run the daemon as a child process whose stdout and stderr are
// opened the way launchd opens them, because what matters is what the Go
// runtime and the kernel do with those descriptors.

const childModeEnv = "FRAMELOGD_TEST_CHILD"

func TestMain(m *testing.M) {
	if mode := os.Getenv(childModeEnv); mode != "" {
		os.Exit(childMain(mode))
	}
	os.Exit(m.Run())
}

// childMain is a daemon process. Its HOME is a temp dir, so every config path
// is too. Only "main" goes through mainRun, and only with a catalog it cannot
// open: a full start would watch the real /Volumes.
func childMain(mode string) int {
	if mode == "main" {
		os.Args = []string{"framelogd", "run"}
		main()
		return 0
	}
	if err := childDaemon(mode); err != nil {
		fmt.Fprintf(os.Stderr, "framelogd: %v\n", err)
		return 1
	}
	return 0
}

func childDaemon(mode string) error {
	crash := crashlog.Attach(os.Stderr, config.CrashLogPath, config.PreviousCrashLogPath)
	defer crash.SetAside() //nolint:errcheck
	logger, err := openLogger(config.LogFile, config.CrashLogPath)
	if err != nil {
		return err
	}
	logger.Log(logging.PrefixCore, "framelogd test starting")

	if mode == "panic-at-start" {
		// What the menu bar app could read while this run is starting.
		seen, _ := os.ReadFile(config.CrashLogPath)
		os.WriteFile(filepath.Join(filepath.Dir(config.LogFile), "seen"), seen, 0o644) //nolint:errcheck
		panic(os.Getenv("PANIC_TEXT"))
	}

	if err := initWorkspace(config.Inbox, config.Originals, config.Processed, "", false); err != nil {
		return err
	}
	dbConn, err := db.Open(config.DBPath, false)
	if err != nil {
		return err
	}
	if err := db.InitDB(dbConn); err != nil {
		return err
	}
	ingestP := &ingest.Pipeline{DB: dbConn, Logger: logger, InboxPath: config.Inbox, OriginalsPath: config.Originals}
	outgestP := &outgest.Pipeline{DB: dbConn, Logger: logger, ProcessedPath: config.Processed}
	stop := make(chan struct{})
	go func() {
		// Log what the parent sends, until it closes the pipe.
		for in := bufio.NewScanner(os.Stdin); in.Scan(); {
			logger.Log(logging.PrefixCore, in.Text())
		}
		if mode == "panic-later" {
			panic(os.Getenv("PANIC_TEXT"))
		}
		close(stop)
	}()
	return run(&runConfig{
		dbConn: dbConn, logger: logger, crash: crash,
		ingestPipeline: ingestP, outgestPipeline: outgestP,
		ipcServer: &ipc.Server{
			SocketPath: filepath.Join(os.Getenv("HOME"), "d.sock"),
			Ingest:     ingestP, Outgest: outgestP, Logger: logger, ReadDeadline: time.Second,
		},
		outgestW: &outgestwatcher.Watcher{
			ProcessedPath: config.Processed, Outgest: outgestP, Logger: logger, DebounceDuration: time.Second,
		},
	}, stop)
}

// fakeHome is the home directory of a child daemon.
type fakeHome struct {
	t   *testing.T
	dir string
}

func newFakeHome(t *testing.T) *fakeHome {
	h := &fakeHome{t: t, dir: shortTempDir(t)}
	for _, d := range []string{"Photos", "Library/Logs/Framelog"} {
		if err := os.MkdirAll(filepath.Join(h.dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

func (h *fakeHome) crashLog() string {
	return filepath.Join(h.dir, "Library", "Logs", "Framelog", "crash.log")
}
func (h *fakeHome) previous() string {
	return filepath.Join(h.dir, "Library", "Logs", "Framelog", "crash.previous.log")
}
func (h *fakeHome) logFile() string { return filepath.Join(h.dir, "Photos", "framelog.log") }

func (h *fakeHome) read(path string) string {
	h.t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		h.t.Fatal(err)
	}
	return string(b)
}

func (h *fakeHome) write(path, content string) {
	h.t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		h.t.Fatal(err)
	}
}

func (h *fakeHome) command(mode, panicText string) *exec.Cmd {
	cmd := exec.Command(os.Args[0])
	bin := filepath.Join(h.dir, "bin")
	os.MkdirAll(bin, 0o755) //nolint:errcheck
	fakeScript(h.t, bin, "exiftool", "exit 0")
	cmd.Env = append(os.Environ(), childModeEnv+"="+mode, "PANIC_TEXT="+panicText,
		"HOME="+h.dir, "PATH="+bin+":"+os.Getenv("PATH"))
	return cmd
}

// spawn starts a child as launchd does: stdout and stderr opened separately on
// crash.log, both O_APPEND. Closing the returned pipe ends (or crashes) it.
func (h *fakeHome) spawn(mode, panicText string) (*exec.Cmd, io.WriteCloser) {
	h.t.Helper()
	cmd := h.command(mode, panicText)
	for _, dst := range []*io.Writer{&cmd.Stdout, &cmd.Stderr} {
		f, err := os.OpenFile(h.crashLog(), os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
		if err != nil {
			h.t.Fatal(err)
		}
		defer f.Close()
		*dst = f
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		h.t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { stdin.Close(); cmd.Process.Kill() }) //nolint:errcheck
	return cmd, stdin
}

// crash runs a child that must exit with a failure.
func (h *fakeHome) crash(mode, panicText string) {
	h.t.Helper()
	cmd, stdin := h.spawn(mode, panicText)
	if mode == "panic-later" {
		h.waitHealthy()
	}
	stdin.Close()
	if err := cmd.Wait(); err == nil {
		h.t.Fatalf("%s child exited cleanly, want a crash", mode)
	}
}

// waitHealthy waits until the running child has emptied crash.log.
func (h *fakeHome) waitHealthy() {
	h.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		_, err := os.Stat(filepath.Join(h.dir, "d.sock"))
		if err == nil && h.read(h.crashLog()) == "" {
			return
		}
	}
	h.t.Fatalf("crash.log not empty while the core is up:\n%s", h.read(h.crashLog()))
}

// reason mirrors crashReason in FramelogStatus.swift: what the app shows while
// the core is down.
func (h *fakeHome) reason() string {
	h.t.Helper()
	var tail []string
	for _, line := range strings.Split(h.read(h.crashLog()), "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		if logging.IsLine([]byte(line + " ")) {
			tail = nil
			continue
		}
		tail = append(tail, line)
	}
	for _, line := range tail {
		if strings.HasPrefix(line, "panic:") || strings.HasPrefix(line, "fatal error:") {
			return line
		}
	}
	if len(tail) == 0 {
		return ""
	}
	return tail[len(tail)-1]
}

func (h *fakeHome) wantReason(want string) {
	h.t.Helper()
	if got := h.reason(); got != want {
		h.t.Errorf("crash reason = %q, want %q; crash.log:\n%s", got, want, h.read(h.crashLog()))
	}
}

func TestCrashLog_OrdinaryLinesGoOnlyToLogFile(t *testing.T) {
	h := newFakeHome(t)
	cmd, stdin := h.spawn("healthy", "")
	h.waitHealthy()
	// Checked while the child is alive: a clean exit empties the file anyway.
	fmt.Fprintln(stdin, "logged while up")
	for deadline := time.Now().Add(20 * time.Second); !strings.Contains(h.read(h.logFile()), "logged while up"); {
		if time.Now().After(deadline) {
			t.Fatal("child never logged")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := h.read(h.crashLog()); got != "" {
		t.Errorf("ordinary lines reached launchd's stdout:\n%s", got)
	}
	stdin.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("child: %v\n%s", err, h.read(h.crashLog()))
	}
	if got := h.read(h.crashLog()); got != "" {
		t.Errorf("crash.log not empty after a normal run:\n%s", got)
	}
	if got := h.read(h.previous()); got != "" {
		t.Errorf("a normal run left a previous crash:\n%s", got)
	}
}

func TestCrashLog_TerminalRunEchoesAndLeavesCrashLogAlone(t *testing.T) {
	h := newFakeHome(t)
	h.write(h.crashLog(), "panic: from the launchd job\n")
	out, err := h.command("healthy", "").Output() // stdin is /dev/null: stops at once
	if err != nil {
		t.Fatalf("child: %v", err)
	}
	if !strings.Contains(string(out), "[CORE] framelogd test starting") {
		t.Errorf("log lines not shown on stdout: %q", out)
	}
	h.wantReason("panic: from the launchd job")
}

func TestCrashLog_CrashThenHealthyStart(t *testing.T) {
	h := newFakeHome(t)
	h.crash("panic-later", "first")
	h.wantReason("panic: first")
	if got := h.read(h.crashLog()); !strings.Contains(got, "goroutine ") || strings.Contains(got, "[CORE]") {
		t.Errorf("want a stack trace and no log lines, got:\n%s", got)
	}

	cmd, stdin := h.spawn("healthy", "")
	h.waitHealthy()
	stdin.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	h.wantReason("")
	if got := h.read(h.previous()); !strings.Contains(got, "panic: first") || !strings.Contains(got, "goroutine ") {
		t.Errorf("previous crash not kept:\n%s", got)
	}
}

func TestCrashLog_CrashLoopKeepsShowingItsReason(t *testing.T) {
	t.Run("before the core is up", func(t *testing.T) {
		h := newFakeHome(t)
		h.crash("panic-at-start", "same")
		for range 2 {
			h.crash("panic-at-start", "same")
			h.wantReason("panic: same")
			if seen := h.read(filepath.Join(h.dir, "Photos", "seen")); !strings.Contains(seen, "panic: same") {
				t.Errorf("reason gone while restarting: %q", seen)
			}
		}
		// A loop that changes its cause shows the new one, not the oldest.
		h.crash("panic-at-start", "different")
		h.wantReason("panic: different")
	})
	t.Run("after the core is up", func(t *testing.T) {
		h := newFakeHome(t)
		for i := range 3 {
			h.crash("panic-later", fmt.Sprintf("round %d", i))
			h.wantReason(fmt.Sprintf("panic: round %d", i))
		}
	})
}

// The real main() and mainRun, failing after the logger opened.
func TestCrashLog_FatalErrorFromMainRun(t *testing.T) {
	h := newFakeHome(t)
	if err := os.Mkdir(filepath.Join(h.dir, "Photos", "catalog.db"), 0o755); err != nil {
		t.Fatal(err)
	}
	h.write(h.crashLog(), "panic: stale\n")
	h.crash("main", "")
	if got := h.read(h.crashLog()); !strings.HasPrefix(got, "framelogd: ") || strings.Count(got, "\n") != 1 {
		t.Errorf("crash.log = %q, want only the exit error", got)
	}
	if got := h.read(h.logFile()); !strings.Contains(got, "[CORE] framelogd ") {
		t.Errorf("startup lines missing from framelog.log: %q", got)
	}
	if got := h.read(h.previous()); !strings.Contains(got, "panic: stale") {
		t.Errorf("older crash not kept: %q", got)
	}
}

func TestCrashLog_FailureBeforeLoggerOpens(t *testing.T) {
	h := newFakeHome(t)
	if err := os.Mkdir(h.logFile(), 0o755); err != nil {
		t.Fatal(err)
	}
	h.crash("main", "")
	if got := h.reason(); !strings.HasPrefix(got, "framelogd: logging.New") {
		t.Errorf("crash reason = %q, want the logger error", got)
	}
}

// Upgrading from a version that echoed every line into crash.log.
func TestCrashLog_Upgrade(t *testing.T) {
	ordinary := strings.Repeat("2026-12-20 21:38:42 [CORE] card report: /x.txt\n", 20000)
	for _, tc := range []struct{ name, content, kept string }{
		{"only ordinary lines", ordinary, ""},
		{"an old panic among them", ordinary + "panic: ancient\n\ngoroutine 1 [running]:\n" + ordinary, "panic: ancient\n\ngoroutine 1 [running]:\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newFakeHome(t)
			h.write(h.crashLog(), tc.content)
			h.wantReason("")
			cmd, stdin := h.spawn("healthy", "")
			h.waitHealthy()
			stdin.Close()
			if err := cmd.Wait(); err != nil {
				t.Fatal(err)
			}
			got := h.read(h.previous())
			if tc.kept == "" && got != "" {
				t.Errorf("ordinary lines kept as a crash:\n%.300s", got)
			}
			if !strings.HasSuffix(got, tc.kept) || strings.Contains(got, "[CORE]") {
				t.Errorf("previous = %.300q, want it to end with %q", got, tc.kept)
			}
		})
	}
	t.Run("new version crashes at once", func(t *testing.T) {
		h := newFakeHome(t)
		h.write(h.crashLog(), "panic: ancient\n"+ordinary)
		h.crash("panic-at-start", "new")
		h.wantReason("panic: new")
	})
}
