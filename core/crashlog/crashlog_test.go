package crashlog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func attach(t *testing.T) (*Log, *os.File) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "crash.log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	l := Attach(f, path, filepath.Join(dir, "crash.previous.log"))
	if l == nil {
		t.Fatal("Attach did not recognise the open crash log")
	}
	return l, f
}

func setAside(t *testing.T, l *Log, f *os.File, content string) (moved bool, previous string) {
	t.Helper()
	if _, err := f.WriteString(content); err != nil {
		t.Fatal(err)
	}
	moved, err := l.SetAside()
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(l.path); len(b) != 0 {
		t.Errorf("crash log not emptied: %.100q", b)
	}
	b, _ := os.ReadFile(l.previous)
	return moved, string(b)
}

func TestAttach_OtherFileOrMissing(t *testing.T) {
	l, f := attach(t)
	other := filepath.Join(t.TempDir(), "crash.log")
	if Attach(f, other, "") != nil {
		t.Error("attached to a path that does not exist")
	}
	if err := os.WriteFile(other, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if Attach(f, other, "") != nil {
		t.Error("attached to a different file")
	}
	if Attach(f, l.path, "") == nil {
		t.Error("did not attach to the same file")
	}
	var none *Log
	if moved, err := none.SetAside(); moved || err != nil {
		t.Errorf("nil Log: %v, %v", moved, err)
	}
}

func TestSetAside_KeepsEverythingButLogLines(t *testing.T) {
	l, f := attach(t)
	moved, prev := setAside(t, l, f, "2026-06-22 14:03:11 [INGEST] Done\n\n")
	if moved || prev != "" {
		t.Errorf("ordinary lines moved: %v %q", moved, prev)
	}
	// Looks like a log line, but the prefix is not one of ours.
	odd := "2026-06-22 14:03:11 [OTHER] not ours\npanic: x\n\ngoroutine 1 [running]:\nno newline at end"
	moved, prev = setAside(t, l, f, "2026-06-22 14:03:11 [GIT] y\n"+odd)
	if !moved || !strings.HasPrefix(prev, headerPrefix) || !strings.HasSuffix(prev, "===\n"+odd+"\n") {
		t.Errorf("moved=%v previous=%q", moved, prev)
	}
}

func TestSetAside_BoundsPreviousButKeepsNewest(t *testing.T) {
	l, f := attach(t)
	big := strings.Repeat("x", maxPrevious/2) + "\n"
	setAside(t, l, f, "panic: one\n"+big)
	setAside(t, l, f, "panic: two\n")
	_, prev := setAside(t, l, f, "panic: three\n"+big)
	if strings.Contains(prev, "panic: one") || !strings.Contains(prev, "panic: two") || !strings.Contains(prev, "panic: three") {
		t.Error("want the oldest crash dropped and the others kept")
	}
	_, prev = setAside(t, l, f, "panic: four\n"+big+big+big)
	if !strings.HasPrefix(prev, headerPrefix) || !strings.Contains(prev, "panic: four\n"+big+big+big) {
		t.Error("newest crash not kept whole")
	}
}

func TestSetAside_LeavesCrashLogWhenItCannotSave(t *testing.T) {
	l, f := attach(t)
	if err := os.Mkdir(l.previous, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("panic: keep me\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := l.SetAside(); err == nil {
		t.Error("want an error")
	}
	if b, _ := os.ReadFile(l.path); string(b) != "panic: keep me\n" {
		t.Errorf("crash output lost: %q", b)
	}
}
