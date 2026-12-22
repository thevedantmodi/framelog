// crash_child_test.go is the process that gets killed in crash_test.go. The
// test binary re-executes itself: TestMain sees childEnv and becomes either a
// small framelogd (real watcher, ingest, backup and verification) or a fake
// rclone, instead of running tests.
//
// The process dies by a real SIGKILL at a point named by crashAtEnv. When that
// point is inside rclone, the daemon and rclone are both killed, each by its
// exact pid: launchd likewise ends what a dead job leaves running. Nothing is
// ever signalled by name or by process group.
package ingest_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	sqlite3 "github.com/mattn/go-sqlite3"
	"github.com/thevedantmodi/framelog/core/db"
	"github.com/thevedantmodi/framelog/core/ingest"
	"github.com/thevedantmodi/framelog/core/logging"
	"github.com/thevedantmodi/framelog/core/sdcard"
)

const (
	childEnv     = "FRAMELOG_CRASH_CHILD"  // card | ingest | backup | rclone
	rootEnv      = "FRAMELOG_CRASH_ROOT"   // sandbox directory
	crashAtEnv   = "FRAMELOG_CRASH_AT"     // one of the points below; "" = run to the end
	crashNthEnv  = "FRAMELOG_CRASH_NTH"    // which time the point is reached (default 1)
	daemonPidEnv = "FRAMELOG_CRASH_DAEMON" // set by the daemon child for its rclone
)

// Points at which the child can be interrupted.
const (
	atCardCopy      = "card-copy"      // half of a file copied from the card to inbox/
	atImportCopy    = "import-copy"    // half of a file copied from inbox/ to originals/
	atImportCopied  = "import-copied"  // all bytes written to originals/, copy not finished off
	atBeforeInsert  = "before-insert"  // copied, no catalog row
	atAfterInsert   = "after-insert"   // catalog row committed, inbox source still there
	atSourceRemoval = "source-removal" // one of a clip and its sidecar removed from inbox/
	atBackupStart   = "backup-start"   // everything imported, nothing backed up
	atBackupCopy    = "backup-copy"    // half of a file copied to the backup drive
	atCardPulled    = "card-pulled"    // card removed half-way through a file
	atDrivePulled   = "drive-pulled"   // backup drive removed half-way through a file
)

func TestMain(m *testing.M) {
	switch mode := os.Getenv(childEnv); mode {
	case "":
		os.Exit(m.Run())
	case "rclone":
		os.Exit(fakeRcloneMain(os.Args[1:]))
	default:
		if err := childMain(mode, sandbox(os.Getenv(rootEnv))); err != nil {
			fmt.Fprintln(os.Stderr, "child:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
}

var reached = map[string]int{}

// atPoint reports whether the process has now reached the configured point
// for the configured n-th time.
func atPoint(point string) bool {
	if os.Getenv(crashAtEnv) != point {
		return false
	}
	nth := 1
	if v, err := strconv.Atoi(os.Getenv(crashNthEnv)); err == nil {
		nth = v
	}
	reached[point]++
	return reached[point] == nth
}

// die kills this process and, from inside the fake rclone, first the daemon
// child that started it — only if our parent really is that child.
func die() {
	if pid, err := strconv.Atoi(os.Getenv(daemonPidEnv)); err == nil && pid > 1 && pid == os.Getppid() {
		syscall.Kill(pid, syscall.SIGKILL) //nolint:errcheck
	}
	syscall.Kill(os.Getpid(), syscall.SIGKILL) //nolint:errcheck
	select {}
}

func dieAt(point string) {
	if atPoint(point) {
		die()
	}
}

// ---- the sandbox layout, shared by parent and child --------------------------

type sandbox string

func (s sandbox) path(p ...string) string {
	return filepath.Join(append([]string{string(s)}, p...)...)
}
func (s sandbox) inbox() string     { return s.path("Photos", "inbox") }
func (s sandbox) originals() string { return s.path("Photos", "originals") }
func (s sandbox) catalog() string   { return s.path("Photos", "catalog.db") }
func (s sandbox) logFile() string   { return s.path("Photos", "framelog.log") }
func (s sandbox) card() string      { return s.path("Volumes", "Untitled") }
func (s sandbox) cardOut() string   { return s.path("card-out") }
func (s sandbox) drive() string     { return s.path("BackupDrive") }
func (s sandbox) driveOut() string  { return s.path("drive-out") }
func (s sandbox) backup() string    { return s.path("BackupDrive", "originals") }
func (s sandbox) result() string    { return s.path("result.json") }

// childResult is what a child that ran to the end tells the parent.
type childResult struct {
	Safe           bool
	Problems       []string
	BackupOutcome  string
	PendingAtStart bool
}

// ---- the small framelogd ------------------------------------------------------

func childMain(mode string, sb sandbox) error {
	os.Setenv(daemonPidEnv, strconv.Itoa(os.Getpid())) //nolint:errcheck
	logger, err := logging.New(sb.logFile())
	if err != nil {
		return err
	}
	logger.SetEcho(nil)

	// Same pragmas as db.Open, through a driver that can die around the insert.
	sql.Register("sqlite3-crash", crashDriver{})
	conn, err := sql.Open("sqlite3-crash", "file:"+sb.catalog()+"?_journal_mode=WAL&_busy_timeout=2000")
	if err != nil {
		return err
	}
	conn.SetMaxOpenConns(1)
	if err := db.InitDB(conn); err != nil {
		return err
	}
	ingest.SetFileOps(crashingCopy, func(p string) error {
		err := os.Remove(p)
		dieAt(atSourceRemoval)
		return err
	})

	p := &ingest.Pipeline{
		DB: conn, Logger: logger, InboxPath: sb.inbox(), OriginalsPath: sb.originals(),
		ExiftoolPath: sb.path("bin", "exiftool"), RclonePath: sb.path("bin", "rclone"),
		BackupPath: sb.drive(),
	}
	res := childResult{PendingAtStart: p.BackupPending()}
	switch mode {
	case "ingest":
		if _, err := p.RunIngest(); err != nil {
			return err
		}
	case "backup":
		run, err := p.RunBackup()
		if err != nil {
			return err
		}
		res.BackupOutcome = run.Outcome
	case "card":
		reports := make(chan db.CardReport, 1)
		w := &sdcard.Watcher{
			DiskutilPath: sb.path("bin", "diskutil"), RclonePath: sb.path("bin", "rclone"),
			VolumesRoot: sb.path("Volumes"), InboxPath: sb.inbox(), PollInterval: 5 * time.Millisecond,
			Runner: p, Logger: logger, DB: conn, OriginalsPath: sb.originals(),
			ReportsDir: sb.path("Photos", "reports"), BackupPath: func() string { return sb.drive() },
			OnReport: func(r db.CardReport) { reports <- r },
		}
		go w.Run(make(chan struct{})) //nolint:errcheck
		r := <-reports
		res.Safe, res.Problems = r.SafeToFormat, r.Problems
	default:
		return fmt.Errorf("unknown mode %q", mode)
	}
	body, _ := json.Marshal(res)
	return os.WriteFile(sb.result(), body, 0o644)
}

func crashingCopy(dst io.Writer, src io.Reader) (int64, error) {
	if atPoint(atImportCopy) {
		all, _ := io.ReadAll(src)
		dst.Write(all[:len(all)/2]) //nolint:errcheck
		die()
	}
	n, err := io.Copy(dst, src)
	dieAt(atImportCopied)
	return n, err
}

type crashDriver struct{ sqlite3.SQLiteDriver }

func (d crashDriver) Open(dsn string) (driver.Conn, error) {
	c, err := d.SQLiteDriver.Open(dsn)
	if err != nil {
		return nil, err
	}
	return crashConn{c.(*sqlite3.SQLiteConn)}, nil
}

type crashConn struct{ *sqlite3.SQLiteConn }

func (c crashConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	insert := strings.Contains(q, "INSERT INTO photos")
	if insert {
		dieAt(atBeforeInsert)
	}
	res, err := c.SQLiteConn.ExecContext(ctx, q, args)
	if insert {
		dieAt(atAfterInsert) // autocommit: the row is committed when Exec returns
	}
	return res, err
}

// ---- the fake rclone -----------------------------------------------------------

// fakeRcloneMain behaves like `rclone copy` 1.63 and later where it matters
// for interruptions (checked against 1.76): bytes go to
// "<name>.<8 hex>.partial", the modification time is set, and only then is the
// file renamed. With RCLONE_INPLACE=true, and for every rclone before 1.63,
// bytes go straight to the final name; --inplace=false overrides the variable.
// An unknown flag is an error, as in rclone.
func fakeRcloneMain(args []string) int {
	logLine := func(level, msg, object string) {
		b, _ := json.Marshal(map[string]string{"level": level, "msg": msg, "object": object})
		os.Stderr.Write(append(b, '\n')) //nolint:errcheck
	}
	src, dst := args[1], args[2]
	inplace := os.Getenv("RCLONE_INPLACE") == "true"
	var list, exclude string
	var ignoreExisting, immutable bool
	for i := 3; i < len(args); i++ {
		switch args[i] {
		case "--files-from-raw":
			i++
			list = args[i]
		case "--exclude":
			i++
			exclude = args[i]
		case "--ignore-existing":
			ignoreExisting = true
		case "--immutable":
			immutable = true
		case "--inplace=false":
			inplace = false
		case "--modify-window":
			i++
		case "--use-json-log", "-v":
		default:
			logLine("critical", "unknown flag: "+args[i], "")
			return 2
		}
	}

	var rels []string
	if list != "" {
		body, _ := os.ReadFile(list)
		rels = strings.Fields(string(body))
	} else {
		filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error { //nolint:errcheck
			if err == nil && d.Type().IsRegular() {
				rel, _ := filepath.Rel(src, p)
				rels = append(rels, rel)
			}
			return nil
		})
	}
	sort.Strings(rels)

	sb := sandbox(os.Getenv(rootEnv))
	killAt, pullAt, pull := atCardCopy, atCardPulled, func() error { return os.Rename(sb.card(), sb.cardOut()) }
	if dst == sb.backup() {
		dieAt(atBackupStart)
		killAt, pullAt, pull = atBackupCopy, atDrivePulled, func() error { return os.Rename(sb.drive(), sb.driveOut()) }
	}

	exit := 0
	for i, rel := range rels {
		if ok, _ := path.Match(exclude, filepath.Base(rel)); ok {
			continue
		}
		from, to := filepath.Join(src, rel), filepath.Join(dst, rel)
		body, err := os.ReadFile(from)
		if err != nil {
			logLine("error", "Failed to copy: "+err.Error(), rel)
			exit = 1
			continue
		}
		srcInfo, _ := os.Stat(from)
		if have, err := os.Stat(to); err == nil {
			delta := have.ModTime().Sub(srcInfo.ModTime()).Abs()
			if ignoreExisting || (have.Size() == srcInfo.Size() && delta <= time.Second) {
				continue
			}
			if immutable {
				if old, _ := os.ReadFile(to); string(old) == string(body) {
					logLine("error", "Timestamp mismatch between immutable objects", rel)
				}
				logLine("error", "Source and destination exist but do not match: immutable file modified", rel)
				exit = 6
				continue
			}
		}
		os.MkdirAll(filepath.Dir(to), 0o755) //nolint:errcheck
		h := fnv.New32a()
		h.Write([]byte(rel)) //nolint:errcheck
		tmp := fmt.Sprintf("%s.%08x.partial", to, h.Sum32())
		if inplace {
			tmp = to
		}
		if atPoint(killAt) {
			os.WriteFile(tmp, body[:len(body)/2], 0o644) //nolint:errcheck
			die()
		}
		if atPoint(pullAt) {
			os.WriteFile(tmp, body[:len(body)/2], 0o644) //nolint:errcheck
			if err := pull(); err != nil {
				logLine("critical", err.Error(), "")
				return 3
			}
			os.Remove(tmp) //nolint:errcheck — works when the source went, not when the destination did
			for _, r := range rels[i:] {
				logLine("error", "Failed to copy: input/output error", r)
			}
			return 1
		}
		if err := os.WriteFile(tmp, body, 0o644); err != nil {
			logLine("error", "Failed to copy: "+err.Error(), rel)
			exit = 1
			continue
		}
		os.Chtimes(tmp, srcInfo.ModTime(), srcInfo.ModTime()) //nolint:errcheck
		os.Rename(tmp, to)                                    //nolint:errcheck
		logLine("info", "Copied (new)", rel)
	}
	return exit
}
