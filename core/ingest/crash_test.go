// crash_test.go proves that an interruption at any step of an import never
// loses, duplicates or half-writes a photo. Each case starts the real
// pipeline in a separate process, SIGKILLs it at an exact step (see
// crash_child_test.go), then restarts it in a new process and checks the
// files, the catalog and the verdict against the card's own bytes.
package ingest_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/thevedantmodi/framelog/core/backup"
	"github.com/thevedantmodi/framelog/core/config"
	"github.com/thevedantmodi/framelog/core/db"
)

type crashRig struct {
	sandbox
	t     *testing.T
	media map[string]string // SHA-256 → card path of every photo and clip shot
	xml   [][]byte          // clip sidecars
	kept  map[string]os.FileInfo
	rng   *rand.Rand
}

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// newCrashRig builds a sandbox whose library and backup already hold one
// photo and one clip from an earlier, uninterrupted run of the same card, then
// shoots two photos and a clip more. The interrupted run imports those.
func newCrashRig(t *testing.T) *crashRig {
	t.Helper()
	r := &crashRig{sandbox: sandbox(t.TempDir()), t: t, media: map[string]string{}, rng: rand.New(rand.NewSource(1))}
	for _, d := range []string{r.inbox(), r.originals(), r.card(), r.drive(), r.path("bin")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r.script("rclone", fmt.Sprintf("%s=rclone exec '%s' \"$@\"", childEnv, exe))
	r.script("exiftool", `echo '[{"Model":"ILCE-7CM2","DateTimeOriginal":"2026:11:06 14:03:11"}]'`)
	r.script("diskutil", "echo '   Removable Media:  Removable'\necho '   Volume UUID:  CRASH-TEST'")

	r.shoot("DCIM/100MSDCF/DSC00001.ARW", 200_000)
	r.film("C0001", 200_000)
	if res := r.run("card"); !res.Safe {
		t.Fatalf("setup: first import not safe: %v", res.Problems)
	}
	// Timestamps have one-second resolution; make the earlier run clearly older.
	conn, err := db.Open(r.catalog(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, q := range []string{
		"UPDATE photos SET import_timestamp = '2026-01-01T00:00:00Z'",
		"UPDATE backup_runs SET started_at = '2026-01-01T00:00:01Z', finished_at = '2026-01-01T00:00:02Z'",
	} {
		if _, err := conn.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	r.kept = map[string]os.FileInfo{}
	for p := range r.files(r.backup()) {
		if r.kept[p], err = os.Stat(p); err != nil {
			t.Fatal(err)
		}
	}

	r.shoot("DCIM/100MSDCF/DSC00002.ARW", 210_000)
	r.shoot("DCIM/100MSDCF/DSC00003.JPG", 90_000)
	r.film("C0002", 220_000)
	return r
}

func (r *crashRig) script(name, body string) {
	if err := os.WriteFile(r.path("bin", name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		r.t.Fatal(err)
	}
}

func (r *crashRig) shoot(rel string, size int) {
	b := make([]byte, size)
	r.rng.Read(b)
	r.writeCard(rel, b)
	r.media[sum(b)] = rel
}

func (r *crashRig) film(name string, size int) {
	r.shoot("PRIVATE/M4ROOT/CLIP/"+name+".MP4", size)
	xml := []byte(fmt.Sprintf(`<NonRealTimeMeta><CreationDate value="2026-11-06T18:40:10+11:00"/>`+
		`<Device modelName="ILCE-7CM2"/><!-- %s --></NonRealTimeMeta>`, name))
	r.writeCard("PRIVATE/M4ROOT/CLIP/"+name+"M01.XML", xml)
	r.xml = append(r.xml, xml)
}

func (r *crashRig) writeCard(rel string, b []byte) {
	p := filepath.Join(r.card(), rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		r.t.Fatal(err)
	}
}

// command prepares a child process.
func (r *crashRig) command(ctx context.Context, mode string, env ...string) (*exec.Cmd, *bytes.Buffer) {
	exe, err := os.Executable()
	if err != nil {
		r.t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, exe)
	cmd.Env = append(append(os.Environ(), childEnv+"="+mode, rootEnv+"="+string(r.sandbox),
		"GORACE=atexit_sleep_ms=0"), env...) // otherwise every -race child sleeps 1 s on exit
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	return cmd, &out
}

const childTimeout = 2 * time.Minute

// run executes one child to completion and returns what it reported. A "safe
// to format" verdict is checked against the real files every single time.
func (r *crashRig) run(mode string, env ...string) childResult {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), childTimeout)
	defer cancel()
	os.Remove(r.result())
	cmd, out := r.command(ctx, mode, env...)
	if err := cmd.Run(); err != nil {
		r.t.Fatalf("%s run: %v\n%s\n%s", mode, err, out, r.log())
	}
	body, err := os.ReadFile(r.result())
	if err != nil {
		r.t.Fatal(err)
	}
	var res childResult
	if err := json.Unmarshal(body, &res); err != nil {
		r.t.Fatal(err)
	}
	if res.Safe {
		for _, root := range []string{r.originals(), r.backup()} {
			have := map[string]bool{}
			for _, b := range r.files(root) {
				have[sum(b)] = true
			}
			for h, rel := range r.media {
				if !have[h] {
					r.t.Errorf("reported SAFE TO FORMAT, but %s has no intact copy under %s", rel, filepath.Base(filepath.Dir(root)))
				}
			}
		}
	}
	return res
}

// crash executes one child that must die by SIGKILL.
func (r *crashRig) crash(mode string, env ...string) {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), childTimeout)
	defer cancel()
	cmd, out := r.command(ctx, mode, env...)
	err := cmd.Run()
	ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus)
	if ctx.Err() != nil || !ok || !ws.Signaled() || ws.Signal() != syscall.SIGKILL {
		r.t.Fatalf("child was not killed at the crash point: %v\n%s\n%s", err, out, r.log())
	}
}

func (r *crashRig) log() string {
	b, _ := os.ReadFile(r.logFile())
	return string(b)
}

// files reads every regular file below root.
func (r *crashRig) files(root string) map[string][]byte {
	r.t.Helper()
	out := map[string][]byte{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.Type().IsRegular() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			out[p] = b
		}
		return nil
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return out
}

var finalName = regexp.MustCompile(`^\d{8}_\d{6}_([0-9a-f]{8})(\.[a-z0-9]+)$`)

// checkFinalNames asserts that no file with a library name is half-written, in
// originals/ or on the backup. It must hold at every moment, including while
// the process is dead. It returns how many other files (temporaries) exist.
func (r *crashRig) checkFinalNames(when string) (others []string) {
	r.t.Helper()
	for _, root := range []string{r.originals(), r.backup()} {
		for p, b := range r.files(root) {
			rel, _ := filepath.Rel(string(r.sandbox), p)
			m := finalName.FindStringSubmatch(filepath.Base(p))
			switch {
			case m == nil:
				others = append(others, rel)
			case m[2] == config.NRTMetaExtension:
				ok := false
				for _, x := range r.xml {
					ok = ok || bytes.Equal(x, b)
				}
				if !ok {
					r.t.Errorf("%s: %s is a half-written sidecar (%d bytes)", when, rel, len(b))
				}
			default:
				if h := sum(b); h[:8] != m[1] {
					r.t.Errorf("%s: %s is half-written (%d bytes)", when, rel, len(b))
				} else if r.media[h] == "" {
					r.t.Errorf("%s: %s matches no file on the card (%d bytes)", when, rel, len(b))
				}
			}
		}
	}
	return others
}

// checkRecovered asserts the full set of guarantees once the pipeline has
// been restarted and the card has been through it again.
func (r *crashRig) checkRecovered() {
	r.t.Helper()
	if others := r.checkFinalNames("after recovery"); len(others) > 0 {
		r.t.Errorf("leftover files: %v", others)
	}

	// Library: every card file exactly once.
	lib := r.files(r.originals())
	copies := map[string]int{}
	for p, b := range lib {
		if filepath.Ext(p) != config.NRTMetaExtension {
			copies[sum(b)]++
		}
	}
	for h, rel := range r.media {
		if copies[h] != 1 {
			r.t.Errorf("%s is in the library %d times, want 1", rel, copies[h])
		}
	}
	if want := len(r.media) + len(r.xml); len(lib) != want {
		r.t.Errorf("library holds %d files, want %d", len(lib), want)
	}

	// Catalog: one row per file, and each row's file matches.
	conn, err := db.Open(r.catalog(), false)
	if err != nil {
		r.t.Fatal(err)
	}
	defer conn.Close()
	rows, err := conn.Query("SELECT hash, imported_path FROM photos")
	if err != nil {
		r.t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var h, p string
		if err := rows.Scan(&h, &p); err != nil {
			r.t.Fatal(err)
		}
		n++
		if b, ok := lib[p]; !ok || sum(b) != h {
			r.t.Errorf("catalog row %s → %s: file missing or different", h[:8], filepath.Base(p))
		}
		if r.media[h] == "" {
			r.t.Errorf("catalog row %s matches no file on the card", h[:8])
		}
	}
	if n != len(r.media) {
		r.t.Errorf("catalog has %d rows, want %d", n, len(r.media))
	}

	// Backup: the same tree, and nothing already there was replaced.
	bak := r.files(r.backup())
	for p, b := range lib {
		rel, _ := filepath.Rel(r.originals(), p)
		if !bytes.Equal(bak[filepath.Join(r.backup(), rel)], b) {
			r.t.Errorf("backup copy of %s is missing or different", rel)
		}
	}
	if len(bak) != len(lib) {
		r.t.Errorf("backup holds %d files, want %d", len(bak), len(lib))
	}
	r.checkKept()

	// Inbox: clean, apart from real duplicates.
	dup := filepath.Join(r.inbox(), config.DuplicatesDirName) + string(filepath.Separator)
	for p, b := range r.files(r.inbox()) {
		isDup := strings.HasPrefix(p, dup) && (copies[sum(b)] == 1 || strings.EqualFold(filepath.Ext(p), config.NRTMetaExtension))
		if !isDup {
			rel, _ := filepath.Rel(r.inbox(), p)
			r.t.Errorf("left in inbox/: %s (%d bytes)", rel, len(b))
		}
	}

	// The card itself was only ever read.
	card := map[string]bool{}
	for _, b := range r.files(r.card()) {
		card[sum(b)] = true
	}
	for h, rel := range r.media {
		if !card[h] {
			r.t.Errorf("%s on the card was changed or deleted", rel)
		}
	}
}

// checkKept asserts that files backed up before the interruption are the very
// same files afterwards, not rewritten copies.
func (r *crashRig) checkKept() {
	r.t.Helper()
	for p, before := range r.kept {
		after, err := os.Stat(p)
		if err != nil || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) || before.Size() != after.Size() {
			r.t.Errorf("backup file %s was replaced", filepath.Base(p))
		}
	}
}

// recoveries are what may happen between the restart and the card going
// through the pipeline again. The daemon comes back on its own; the user can
// press Retry Backup or Import before the card is back in.
var recoveries = []struct {
	name string
	do   func(r *crashRig)
}{
	{"card", func(*crashRig) {}},
	{"backup_now,card", func(r *crashRig) { r.run("backup") }},
	{"ingest_now,card", func(r *crashRig) { r.run("ingest") }},
}

// TestCrash_SIGKILL kills the process at every step of an import and checks
// the guarantees both while it is dead and after each kind of restart.
func TestCrash_SIGKILL(t *testing.T) {
	points := []struct {
		name, at, nth string
		env           []string
	}{
		{"card to inbox", atCardCopy, "2", nil},
		{"card to inbox, rclone in-place", atCardCopy, "2", []string{"RCLONE_INPLACE=true"}},
		{"inbox to originals", atImportCopy, "2", nil},
		{"inbox to originals, clip sidecar", atImportCopy, "4", nil}, // JPG/ARW, clip, its XML
		{"inbox to originals, all bytes written", atImportCopied, "2", nil},
		{"copied, before insert", atBeforeInsert, "2", nil},
		{"inserted, before source removal", atAfterInsert, "2", nil},
		{"inserted, before clip source removal", atAfterInsert, "3", nil},
		{"between clip and sidecar removal", atSourceRemoval, "3", nil},
		{"before backup", atBackupStart, "1", nil},
		{"during backup", atBackupCopy, "2", nil},
		{"during backup, rclone in-place", atBackupCopy, "2", []string{"RCLONE_INPLACE=true"}},
	}
	for _, pt := range points {
		for _, rec := range recoveries {
			pt, rec := pt, rec
			t.Run(pt.name+"/"+rec.name, func(t *testing.T) {
				t.Parallel()
				r := newCrashRig(t)
				r.crash("card", append(pt.env, crashAtEnv+"="+pt.at, crashNthEnv+"="+pt.nth)...)
				r.checkFinalNames("while dead")
				rec.do(r)
				r.checkFinalNames("after restart")
				if res := r.run("card"); !res.Safe {
					t.Errorf("card not safe after recovery: %v", res.Problems)
				}
				r.checkRecovered()
			})
		}
	}
}

// TestCrash_BackupResumesWithoutCard covers a kill after the last photo was
// imported: nothing in inbox/ is left to trigger the backup, so the daemon
// itself must know the drive is behind.
func TestCrash_BackupResumesWithoutCard(t *testing.T) {
	for _, at := range []string{atBackupStart, atBackupCopy} {
		at := at
		t.Run(at, func(t *testing.T) {
			t.Parallel()
			r := newCrashRig(t)
			r.crash("card", crashAtEnv+"="+at)
			res := r.run("ingest")
			if !res.PendingAtStart {
				t.Error("status after restart says the backup is up to date")
			}
			r.checkRecovered()
			if res := r.run("ingest"); res.PendingAtStart {
				t.Error("backup still pending after it completed")
			}
		})
	}
}

// TestCrash_CardPulled removes the card half-way through a file, then puts it
// back.
func TestCrash_CardPulled(t *testing.T) {
	for _, nth := range []string{"1", "2"} {
		nth := nth
		t.Run("file "+nth, func(t *testing.T) {
			t.Parallel()
			r := newCrashRig(t)
			res := r.run("card", crashAtEnv+"="+atCardPulled, crashNthEnv+"="+nth)
			if res.Safe {
				t.Error("a card that was pulled out mid-copy was reported safe to format")
			}
			r.checkFinalNames("card out")
			if err := os.Rename(r.cardOut(), r.card()); err != nil {
				t.Fatal(err)
			}
			if res := r.run("card"); !res.Safe {
				t.Errorf("card not safe after re-insertion: %v", res.Problems)
			}
			r.checkRecovered()
		})
	}
}

// TestCrash_BackupDrivePulled removes the backup drive half-way through a
// file, then reconnects it.
func TestCrash_BackupDrivePulled(t *testing.T) {
	for _, retry := range []string{"ingest", "backup", "card"} {
		retry := retry
		t.Run(retry, func(t *testing.T) {
			t.Parallel()
			r := newCrashRig(t)
			if res := r.run("card", crashAtEnv+"="+atDrivePulled, crashNthEnv+"=2"); res.Safe {
				t.Error("safe to format with the backup drive gone")
			}
			if err := os.Rename(r.driveOut(), r.drive()); err != nil {
				t.Fatal(err)
			}
			r.checkFinalNames("reconnected")
			if res := r.run(retry); !res.PendingAtStart {
				t.Error("backup not pending after the drive was pulled")
			}
			r.checkRecovered()
			if res := r.run("card"); !res.Safe {
				t.Errorf("card not safe after the backup was completed: %v", res.Problems)
			}
		})
	}
}

// TestCrash_TruncatedInboxFile covers a half-copied file already sitting in
// inbox/ under its real name, as an older Framelog, an rclone before 1.63 or a
// power cut can leave it. The card still has the whole file, so it must win.
func TestCrash_TruncatedInboxFile(t *testing.T) {
	t.Parallel()
	r := newCrashRig(t)
	for src, dst := range map[string]string{
		"DCIM/100MSDCF/DSC00002.ARW":       "100MSDCF/DSC00002.ARW",
		"PRIVATE/M4ROOT/CLIP/C0002.MP4":    "C0002.MP4",
		"PRIVATE/M4ROOT/CLIP/C0002M01.XML": "C0002M01.XML",
	} {
		b, err := os.ReadFile(filepath.Join(r.card(), src))
		if err != nil {
			t.Fatal(err)
		}
		r.plantInbox(dst, b[:len(b)/3])
	}
	if res := r.run("card"); !res.Safe {
		t.Errorf("card not safe: %v", res.Problems)
	}
	r.checkRecovered()
}

// TestCrash_OtherPhotoInInboxIsKept is the limit of the rule above: a file
// that merely shares a card file's name is somebody's photo. It must be
// imported, never deleted or overwritten, even though it is smaller.
func TestCrash_OtherPhotoInInboxIsKept(t *testing.T) {
	t.Parallel()
	r := newCrashRig(t)
	other := bytes.Repeat([]byte("other photo "), 2_000)
	r.plantInbox("100MSDCF/DSC00002.ARW", other)
	if res := r.run("card"); res.Safe {
		t.Error("safe to format although the card's own DSC00002.ARW was not copied")
	}
	r.media[sum(other)] = "inbox/100MSDCF/DSC00002.ARW"
	r.writeCard("DCIM/100MSDCF/DSC00009.ARW", other) // so checkRecovered accounts for it
	if res := r.run("card"); !res.Safe {
		t.Errorf("card not safe on the next insertion: %v", res.Problems)
	}
	r.checkRecovered()
}

func (r *crashRig) plantInbox(rel string, b []byte) {
	p := filepath.Join(r.inbox(), rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		r.t.Fatal(err)
	}
}

// TestCrash_RealRclone repeats the two rclone kills with the installed rclone
// (skipped without one), because the fake's temporary-name behaviour is only
// worth something if the real one does the same.
func TestCrash_RealRclone(t *testing.T) {
	rclone, err := backup.FindRclone()
	if err != nil {
		t.Skip("rclone not installed")
	}
	for _, step := range []string{"card to inbox", "backup"} {
		for _, inplace := range []string{"false", "true"} {
			step, inplace := step, inplace
			t.Run(step+"/RCLONE_INPLACE="+inplace, func(t *testing.T) {
				t.Parallel()
				r := newCrashRig(t)
				r.shoot("DCIM/100MSDCF/DSC00004.ARW", 6_000_000)
				watch := r.inbox()
				env := []string{"RCLONE_CONFIG=/dev/null", "RCLONE_INPLACE=" + inplace}
				// Slow, and without clonefile, so the big file is copied byte by byte.
				slow := "RCLONE_BWLIMIT=1M RCLONE_DISABLE=copy RCLONE_LOCAL_NO_CLONE=true "
				pidFile := r.path("rclone.pid")
				slow = fmt.Sprintf("echo $$ > '%s.new' && mv '%s.new' '%s'\n", pidFile, pidFile, pidFile) + slow
				if step == "backup" {
					watch = r.backup()
					r.script("rclone", fmt.Sprintf(`case "$3" in */BackupDrive/*) %s exec '%s' "$@";; esac`+"\nexec '%s' \"$@\"", slow, rclone, rclone))
				} else {
					r.script("rclone", fmt.Sprintf("%s exec '%s' \"$@\"", slow, rclone))
				}

				ctx, cancel := context.WithTimeout(context.Background(), childTimeout)
				defer cancel()
				cmd, out := r.command(ctx, "card", env...)
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				// Wait for the big file to be part-way: under any name, more
				// than a small file's size and less than its own.
				for partial := false; !partial; {
					if ctx.Err() != nil {
						t.Fatalf("big file never seen part-way\n%s\n%s", out, r.log())
					}
					time.Sleep(5 * time.Millisecond)
					filepath.WalkDir(watch, func(p string, d fs.DirEntry, err error) error { //nolint:errcheck
						if err == nil && !d.IsDir() {
							if fi, err := d.Info(); err == nil && fi.Size() > 400_000 && fi.Size() < 6_000_000 {
								partial = true
							}
						}
						return nil
					})
				}
				// The wrapper script execs rclone, so the pid it wrote is rclone's.
				body, err := os.ReadFile(pidFile)
				if err != nil {
					t.Fatal(err)
				}
				pid, err := strconv.Atoi(strings.TrimSpace(string(body)))
				if err != nil || pid <= 1 {
					t.Fatalf("rclone pid %q", body)
				}
				cmd.Process.Kill()                 //nolint:errcheck
				syscall.Kill(pid, syscall.SIGKILL) //nolint:errcheck
				cmd.Wait()                         //nolint:errcheck

				r.script("rclone", fmt.Sprintf("exec '%s' \"$@\"", rclone))
				r.checkFinalNames("while dead")
				r.run("ingest", env...)
				if res := r.run("card", env...); !res.Safe {
					t.Errorf("card not safe after recovery: %v", res.Problems)
				}
				r.checkRecovered()
			})
		}
	}
}
