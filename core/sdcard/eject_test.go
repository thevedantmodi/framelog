package sdcard

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestEject(t *testing.T) {
	bin, volumes := t.TempDir(), t.TempDir()
	calls := filepath.Join(bin, "ejected")
	w := &Watcher{VolumesRoot: volumes, Logger: openTestLogger(t), DiskutilPath: writeFakeBin(t, bin, "diskutil", `
case "$1 $2" in
  "info "*Fixed*) echo "   Removable Media:           Fixed" ;;
  "info "*) echo "   Removable Media:           Removable" ;;
  "eject "*Busy*) echo "dissented by PID 1"; exit 1 ;;
  "eject "*) echo "$2" >> "`+calls+`" ;;
esac`)}
	for _, name := range []string{"Card", "Busy", "Fixed"} {
		if err := os.MkdirAll(filepath.Join(volumes, name, "DCIM"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(volumes, "Stick"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]error{
		"Fixed": ErrNoCard, "Stick": ErrNoCard, "Gone": ErrNoCard, "": ErrNoCard, "..": ErrNoCard,
		"../" + filepath.Base(volumes) + "/Card": ErrNoCard, "Busy": ErrEjectFailed,
	} {
		if err := w.Eject(name); !errors.Is(err, want) {
			t.Errorf("Eject(%q) = %v, want %v", name, err, want)
		}
	}
	w.cardMu.Lock()
	if err := w.Eject("Card"); !errors.Is(err, ErrCardBusy) {
		t.Errorf("while the card is in use: %v", err)
	}
	w.cardMu.Unlock()
	if _, err := os.Stat(calls); err == nil {
		t.Error("something was ejected")
	}
	if err := w.Eject("Card"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(calls); string(b) != filepath.Join(volumes, "Card")+"\n" {
		t.Errorf("ejected %q", b)
	}
}
