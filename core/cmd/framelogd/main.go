// Package main is the framelogd daemon — the Go side of Framelog (FL-304).
// It wires together all Phase 1–3 packages and exposes three subcommands:
//
//	framelogd run      – start the daemon loop (this is what launchd runs)
//	framelogd install  – write the launchd plist and bootstrap the agent
//	framelogd uninstall – bootout the agent and remove the plist
//	framelogd --version – print the build version and exit
//	framelogd xmp-sync [on|off] – show or set XMP sidecar + git sync
//	framelogd clean-xmp [--dry-run] – delete every .xmp sidecar in originals/
//
// install/uninstall are EXPLICIT subcommands — they never fire as a side effect
// of a bare `framelogd` invocation. Auto-installing a launchd agent as a side
// effect of every `go run` or manual test invocation would be a footgun.
package main

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/thevedantmodi/framelog/core/activity"
	"github.com/thevedantmodi/framelog/core/backup"
	"github.com/thevedantmodi/framelog/core/cardverify"
	"github.com/thevedantmodi/framelog/core/config"
	"github.com/thevedantmodi/framelog/core/crashlog"
	"github.com/thevedantmodi/framelog/core/db"
	"github.com/thevedantmodi/framelog/core/exif"
	"github.com/thevedantmodi/framelog/core/gitops"
	"github.com/thevedantmodi/framelog/core/ingest"
	"github.com/thevedantmodi/framelog/core/ipc"
	"github.com/thevedantmodi/framelog/core/launchd"
	"github.com/thevedantmodi/framelog/core/librarycheck"
	"github.com/thevedantmodi/framelog/core/logging"
	"github.com/thevedantmodi/framelog/core/outgest"
	"github.com/thevedantmodi/framelog/core/outgestwatcher"
	"github.com/thevedantmodi/framelog/core/sdcard"
	"github.com/thevedantmodi/framelog/core/upload"
	"github.com/thevedantmodi/framelog/core/xmp"
	"github.com/thevedantmodi/framelog/core/xmpwatcher"
)

// Version is stamped by the build system:
//
//	go build -ldflags "-X main.Version=$(cat ../../VERSION)"
//
// Stays "dev" for `go run` and untagged test builds.
var Version = "dev"

// plistPath is where Install writes the launchd agent plist.
func plistPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", launchd.Label+".plist")
}

// initWorkspace creates inbox/, originals/, and processed/ if they do not exist,
// and runs `git init` inside originals/ the first time (when originals/.git is
// absent). Idempotent — safe to call on every daemon startup. The git repo
// is only set up with XMP sync on; with it off an existing repo is left as is.
func initWorkspace(inbox, originals, processed, gitPath string, xmpSync bool) error {
	for _, dir := range []string{inbox, originals, processed} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("initWorkspace: mkdir %s: %w", dir, err)
		}
	}
	// Export folders (web/, full/, print/) and edits/, which nothing touches.
	for _, name := range append([]string{"edits"}, config.ExportDirs...) {
		if err := os.MkdirAll(filepath.Join(processed, name), 0o755); err != nil {
			return fmt.Errorf("initWorkspace: mkdir %s: %w", name, err)
		}
	}
	if !xmpSync {
		return nil
	}
	if _, err := os.Stat(filepath.Join(originals, ".git")); os.IsNotExist(err) {
		out, err := exec.Command(gitPath, "-C", originals, "init").CombinedOutput()
		if err != nil {
			return fmt.Errorf("initWorkspace: git init %s: %w\n%s", originals, err, out)
		}
	}

	// Only track .xmp sidecars — photo bytes are large binaries that make
	// git add -A slow (git must SHA-1 every byte). The photos themselves are
	// safe in originals/; git is only here to version the XMP edits.
	gitignore := filepath.Join(originals, ".gitignore")
	if _, err := os.Stat(gitignore); os.IsNotExist(err) {
		ignore := "# managed by framelogd — only XMP sidecars are tracked\n*\n!*/\n!*.xmp\n!.gitignore\n"
		if err := os.WriteFile(gitignore, []byte(ignore), 0o644); err != nil {
			return fmt.Errorf("initWorkspace: write .gitignore: %w", err)
		}
	}

	return nil
}

func main() {
	args := os.Args[1:]

	if len(args) == 0 || args[0] == "run" {
		if err := mainRun(); err != nil {
			fmt.Fprintf(os.Stderr, "framelogd: %v\n", err)
			os.Exit(1)
		}
		return
	}

	switch args[0] {
	case "--version", "-version", "version":
		fmt.Println(Version)

	case "install":
		// Parse optional --remote <url> flag.
		var remoteURL string
		installArgs := args[1:]
		for i := 0; i < len(installArgs); i++ {
			if installArgs[i] == "--remote" && i+1 < len(installArgs) {
				remoteURL = strings.TrimSpace(installArgs[i+1])
				i++
			}
		}

		launchctlPath, err := launchd.FindLaunchctl()
		if err != nil {
			fmt.Fprintf(os.Stderr, "framelogd install: %v\n", err)
			os.Exit(1)
		}
		execPath, err := os.Executable()
		if err != nil {
			fmt.Fprintf(os.Stderr, "framelogd install: %v\n", err)
			os.Exit(1)
		}
		home, _ := os.UserHomeDir()

		userCfg, err := config.ReadUserConfig()
		if err != nil {
			fmt.Fprintf(os.Stderr, "framelogd install: read config: %v\n", err)
			os.Exit(1)
		}
		var warning string
		remoteURL, warning = installRemote(remoteURL, userCfg.XMPSync)
		if warning != "" {
			fmt.Fprintln(os.Stderr, "framelogd install: "+warning)
		}
		gitPath, gitErr := gitops.FindGit()
		if gitErr != nil && userCfg.XMPSync {
			fmt.Fprintf(os.Stderr, "framelogd install: %v\n", gitErr)
			os.Exit(1)
		}
		if err := initWorkspace(config.Inbox, config.Originals, config.Processed, gitPath, userCfg.XMPSync); err != nil {
			fmt.Fprintf(os.Stderr, "framelogd install: %v\n", err)
			os.Exit(1)
		}

		if remoteURL != "" {
			if ok, _ := gitops.HasRemote(gitPath, config.Originals); !ok {
				out, err := exec.Command(gitPath, "-C", config.Originals, "remote", "add", "origin", remoteURL).CombinedOutput()
				if err != nil {
					fmt.Fprintf(os.Stderr, "framelogd install: git remote add: %v\n%s", err, out)
					os.Exit(1)
				}
			}
		}

		if err := launchd.Install(launchctlPath, plistPath(), execPath, home); err != nil {
			fmt.Fprintf(os.Stderr, "framelogd install: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("framelogd: installed and bootstrapped")

	case "uninstall":
		launchctlPath, err := launchd.FindLaunchctl()
		if err != nil {
			fmt.Fprintf(os.Stderr, "framelogd uninstall: %v\n", err)
			os.Exit(1)
		}
		if err := launchd.Uninstall(launchctlPath, plistPath()); err != nil {
			fmt.Fprintf(os.Stderr, "framelogd uninstall: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("framelogd: uninstalled")

	case "xmp-sync":
		if err := xmpSyncCmd(args[1:]); err != nil {
			fmt.Fprintf(os.Stderr, "framelogd xmp-sync: %v\n", err)
			os.Exit(1)
		}

	case "clean-xmp":
		if err := cleanXMPCmd(args[1:], config.Originals); err != nil {
			fmt.Fprintf(os.Stderr, "framelogd clean-xmp: %v\n", err)
			os.Exit(1)
		}

	default:
		fmt.Fprintf(os.Stderr, "usage: framelogd [run|install|uninstall|xmp-sync [on|off]|clean-xmp [--dry-run]|--version]\n")
		os.Exit(1)
	}
}

// xmpSyncCmd shows (no args) or sets ("on"/"off") config.UserConfig.XMPSync.
// The daemon reads it at startup, so a change needs a restart.
func xmpSyncCmd(args []string) error {
	if len(args) == 0 {
		cfg, err := config.ReadUserConfig()
		if err != nil {
			return err
		}
		fmt.Println(onOff(cfg.XMPSync))
		return nil
	}
	var on bool
	switch args[0] {
	case "on":
		on = true
	case "off":
	default:
		return fmt.Errorf("want on or off, got %q", args[0])
	}
	if err := config.UpdateUserConfig(func(u *config.UserConfig) { u.XMPSync = on }); err != nil {
		return err
	}
	fmt.Printf("XMP sync %s. Restart the daemon to apply: launchctl kickstart -k gui/%d/%s\n",
		onOff(on), os.Getuid(), launchd.Label)
	return nil
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

// cleanXMPCmd deletes every .xmp sidecar under originals (keeping .git/, so
// they stay recoverable). Refused while XMP sync is on: the watcher would
// commit the deletions and ingest would write new sidecars straight away.
func cleanXMPCmd(args []string, originals string) error {
	dryRun := false
	for _, a := range args {
		switch a {
		case "--dry-run", "-n":
			dryRun = true
		default:
			return fmt.Errorf("unknown flag %q (usage: framelogd clean-xmp [--dry-run])", a)
		}
	}
	cfg, err := config.ReadUserConfig()
	if err != nil {
		return err
	}
	if cfg.XMPSync {
		return errors.New("XMP sync is on — run `framelogd xmp-sync off` and restart the daemon first")
	}
	res, err := xmp.Clean(originals, dryRun)
	for _, p := range res.Found {
		rel, relErr := filepath.Rel(originals, p)
		if relErr != nil {
			rel = p
		}
		fmt.Println(rel)
	}
	if err != nil {
		return fmt.Errorf("%w (%d removed before the error)", err, res.Removed)
	}
	if dryRun {
		fmt.Printf("%d .xmp sidecar(s) would be removed (dry run)\n", len(res.Found))
	} else {
		fmt.Printf("%d .xmp sidecar(s) removed; originals/.git still holds them\n", res.Removed)
	}
	return nil
}

// runConfig holds injected dependencies for the daemon loop. Having an explicit
// struct (instead of reading globals in run) makes the daemon fully testable.
type runConfig struct {
	dbConn          *sql.DB
	logger          *logging.Logger
	ingestPipeline  *ingest.Pipeline
	outgestPipeline *outgest.Pipeline
	ipcServer       *ipc.Server
	xmpW            *xmpwatcher.Watcher // nil when XMP sync is off
	outgestW        *outgestwatcher.Watcher
	sdcardW         *sdcard.Watcher // nil when diskutil not found
	checker         *librarycheck.Checker // nil in tests that don't need it
	crash           *crashlog.Log   // nil unless launchd captures our output
}

// statusProvider bridges ipc.StatusProvider across the package-boundary gap.
// All four packages (ingest, outgest, db, backup) are imported in main, so
// the wrapper naturally lives here rather than in the ipc package.
type statusProvider struct {
	ingestPipeline  *ingest.Pipeline
	outgestPipeline *outgest.Pipeline
	dbConn          *sql.DB
	configSetter    *configSetter
}

func (s *statusProvider) IngestRunning() bool         { return s.ingestPipeline.IngestRunning() }
func (s *statusProvider) OutgestRunning() bool        { return s.outgestPipeline.OutgestRunning() }
func (s *statusProvider) PhotoCount() (int, error)    { return db.PhotoCount(s.dbConn) }
func (s *statusProvider) LastImport() (string, error) { return db.LastImport(s.dbConn) }
func (s *statusProvider) BackupDriveMounted() bool {
	return backup.IsDriveMounted(s.configSetter.backupPath())
}
func (s *statusProvider) BackupConfigured() bool { return s.configSetter.backupPath() != "" }

// Paused reads only the ingest pipeline's flag — pauseController always sets
// both pipelines together, so the two are never out of sync in practice.
func (s *statusProvider) Paused() bool { return s.ingestPipeline.Paused() }

// reportProvider implements ipc.ReportProvider: live activity plus the
// backup and card-verification history stored in catalog.db.
type reportProvider struct {
	tracker        *activity.Tracker
	backupPath     func() string
	ingestPipeline *ingest.Pipeline
	dbConn         *sql.DB
	// preview returns the mounted card's quick preview; nil when the SD card
	// watcher is disabled.
	preview func() *cardverify.Preview
}

func (r *reportProvider) CardPreview() *cardverify.Preview {
	if r.preview == nil {
		return nil
	}
	return r.preview()
}

func (r *reportProvider) Activity() activity.Snapshot { return r.tracker.Snapshot() }

func (r *reportProvider) LastCard() (*db.CardReport, error) { return db.LastCardReport(r.dbConn) }
func (r *reportProvider) RecentCards(n int) ([]db.CardReport, error) {
	return db.RecentCardReports(r.dbConn, n)
}

func (r *reportProvider) CardReport(id int64) (*db.CardReport, []db.CardReportFile, error) {
	return db.CardReportByID(r.dbConn, id)
}

func (r *reportProvider) Backup() (ipc.BackupSummary, error) {
	sum := ipc.BackupSummary{Path: r.backupPath(), Pending: r.ingestPipeline.BackupPending()}
	last, err := db.LastBackupRun(r.dbConn)
	if err != nil {
		return sum, err
	}
	if last != nil {
		sum.LastOutcome = last.Outcome
		sum.LastError = last.Error
		sum.LastRunAt = last.FinishedAt
		sum.FilesCopied = last.FilesCopied
		sum.FilesFailed = last.FilesFailed
		sum.FilesKept = last.FilesKept
	}
	if sum.Path != "" {
		if sum.CatalogError, err = db.LastCatalogError(r.dbConn, sum.Path); err != nil {
			return sum, err
		}
	}
	sum.LastSuccessAt, err = db.LastSuccessfulBackupAt(r.dbConn)
	return sum, err
}

// pauseController implements ipc.PauseController: "pause framelog" is a
// single global toggle that pauses/resumes ingest and outgest together.
type pauseController struct {
	ingestPipeline  *ingest.Pipeline
	outgestPipeline *outgest.Pipeline
}

func (p *pauseController) Pause() {
	p.ingestPipeline.Pause()
	p.outgestPipeline.Pause()
}

func (p *pauseController) Resume() {
	p.ingestPipeline.Resume()
	p.outgestPipeline.Resume()
}

// uploadProvider implements ipc.Uploader: the uploader plus its settings.
type uploadProvider struct {
	*upload.Uploader
	mu  sync.Mutex
	url string
	// configured is cached: reading the Keychain runs a subprocess, which the
	// status command must not wait for.
	configured bool
}

func (p *uploadProvider) siteURL() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.url
}

func (p *uploadProvider) Summary() ipc.UploadSummary {
	p.mu.Lock()
	defer p.mu.Unlock()
	return ipc.UploadSummary{URL: p.url, Configured: p.configured}
}

// Configure saves the site address and, when given, a new token.
func (p *uploadProvider) Configure(rawURL, token string) error {
	url, err := upload.ValidateURL(rawURL)
	if err != nil {
		return err
	}
	if token != "" {
		if p.SecurityPath == "" {
			return errors.New("the security tool was not found")
		}
		if err := upload.SaveToken(p.SecurityPath, token); err != nil {
			return err
		}
	}
	if err := config.UpdateUserConfig(func(c *config.UserConfig) { c.UploadURL = url }); err != nil {
		return err
	}
	configured := upload.ReadToken(p.SecurityPath) != ""
	p.mu.Lock()
	defer p.mu.Unlock()
	p.url, p.configured = url, configured
	return nil
}

// configSetter implements ipc.ConfigSetter: persists the new path to disk and
// propagates it to the running ingest pipeline without a daemon restart.
type configSetter struct {
	pipeline *ingest.Pipeline
	mu       sync.RWMutex
	path     string
}

func (c *configSetter) backupPath() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.path
}

func (c *configSetter) SetBackupPath(path string) error {
	if err := config.UpdateUserConfig(func(u *config.UserConfig) { u.BackupPath = path }); err != nil {
		return fmt.Errorf("persist backup path: %w", err)
	}
	c.mu.Lock()
	c.path = path
	c.mu.Unlock()
	c.pipeline.SetBackupPath(path)
	return nil
}

// SetImportTypes validates, persists, then applies the import file types.
// nil restores the defaults (and is persisted as "never chosen", so types
// added in later versions are picked up automatically).
func (c *configSetter) SetImportTypes(types []string) error {
	var valid []string
	if types != nil {
		var err error
		if valid, err = config.ValidateImportExtensions(types); err != nil {
			return err
		}
	}
	if err := config.UpdateUserConfig(func(u *config.UserConfig) { u.ImportTypes = valid }); err != nil {
		return fmt.Errorf("persist import types: %w", err)
	}
	return config.SetImportExtensions(valid)
}

// mainRun resolves all binaries, opens the DB, wires the pipeline, and runs
// until SIGINT/SIGTERM.
func mainRun() error {
	// Under launchd, stderr is the crash log. Deferred first so it runs last,
	// right before main prints the error returned here or the runtime prints a
	// panic: the menu bar app then shows this exit's reason and not one left
	// by an earlier run. Until that moment the earlier reason stays visible.
	crash := crashlog.Attach(os.Stderr, config.CrashLogPath, config.PreviousCrashLogPath)
	defer crash.SetAside() //nolint:errcheck — the logger is closed by now

	// --- Required binaries (fatal if absent) ---
	exiftoolPath, err := exif.FindExiftool()
	if err != nil {
		return fmt.Errorf("required binary not found: %w", err)
	}
	// git is required only with XMP sync on — checked once user config is read.
	gitPath, gitErr := gitops.FindGit()

	// --- Optional binaries (degrade gracefully) ---
	pmsetPath, _ := gitops.FindPmset()
	pgrepPath, _ := xmpwatcher.FindPgrep()
	diskutilPath, diskutilErr := sdcard.FindDiskutil()
	rclonePath, _ := backup.FindRclone()
	trashPath, _ := ingest.FindTrash()

	// --- Logger ---
	if err := os.MkdirAll(filepath.Dir(config.LogFile), 0o755); err != nil {
		return fmt.Errorf("mkdir log dir: %w", err)
	}
	logger, err := openLogger(config.LogFile, config.CrashLogPath)
	if err != nil {
		return err
	}
	defer logger.Close()

	// Load persisted user config; fall back to env var.
	userCfg, err := config.ReadUserConfig()
	if err != nil {
		logger.Log(logging.PrefixCore, fmt.Sprintf("WARN could not read user config: %v", err))
	}
	if userCfg.ImportTypes != nil {
		if err := config.SetImportExtensions(userCfg.ImportTypes); err != nil {
			logger.Log(logging.PrefixCore, fmt.Sprintf("WARN ignoring saved file types, using defaults: %v", err))
		}
	}
	if userCfg.XMPSync && gitErr != nil {
		return fmt.Errorf("required binary not found (XMP sync is on): %w", gitErr)
	}
	initialBackupPath := userCfg.BackupPath
	if initialBackupPath == "" {
		initialBackupPath = config.BackupPath // env var fallback
	}

	logger.Log(logging.PrefixCore, fmt.Sprintf("framelogd %s starting", Version))
	logger.Log(logging.PrefixCore, fmt.Sprintf("exiftool: %s", exiftoolPath))
	if userCfg.XMPSync {
		logger.Log(logging.PrefixCore, fmt.Sprintf("XMP sync on — git: %s", gitPath))
	} else {
		logger.Log(logging.PrefixCore, "XMP sync off — no sidecars written, no git commits")
	}

	// Log optional binary status so the operator can verify degraded-mode decisions
	// without guessing. Each "not found" case documents the specific capability lost.
	if pmsetPath != "" {
		logger.Log(logging.PrefixCore, fmt.Sprintf("pmset: %s", pmsetPath))
	} else {
		logger.Log(logging.PrefixCore, "pmset not found — git push not gated on AC power (will always attempt)")
	}
	if pgrepPath != "" {
		logger.Log(logging.PrefixCore, fmt.Sprintf("pgrep: %s", pgrepPath))
	} else {
		logger.Log(logging.PrefixCore, "pgrep not found — Lightroom-running check skipped (XMP commits will always push)")
	}
	if diskutilErr == nil {
		logger.Log(logging.PrefixCore, fmt.Sprintf("diskutil: %s", diskutilPath))
	} else {
		logger.Log(logging.PrefixCore, "diskutil not found — SD card watcher disabled")
	}
	if rclonePath != "" {
		logger.Log(logging.PrefixCore, fmt.Sprintf("rclone: %s", rclonePath))
	} else {
		logger.Log(logging.PrefixCore, "rclone not found — backup and SD card watcher disabled")
	}

	if trashPath == "" {
		logger.Log(logging.PrefixCore, "trash not found — photos can't be removed from the panel")
	}

	// --- Work directories + git repo ---
	if err := initWorkspace(config.Inbox, config.Originals, config.Processed, gitPath, userCfg.XMPSync); err != nil {
		return err
	}

	// --- Database ---
	dbConn, err := db.Open(config.DBPath, false)
	if err != nil {
		return fmt.Errorf("db.Open: %w", err)
	}
	defer dbConn.Close()
	if err := db.InitDB(dbConn); err != nil {
		return fmt.Errorf("db.InitDB: %w", err)
	}

	// --- Pipelines ---
	// One tracker shared by every stage of the card → library → backup
	// pipeline, read by the status command for live progress.
	tracker := &activity.Tracker{}
	ingestPipeline := &ingest.Pipeline{
		Activity:      tracker,
		DB:            dbConn,
		Logger:        logger,
		InboxPath:     config.Inbox,
		OriginalsPath: config.Originals,
		ExiftoolPath:  exiftoolPath,
		GitPath:       gitPath,
		PmsetPath:     pmsetPath,
		RclonePath:    rclonePath,
		TrashPath:     trashPath,
		XMPSync:       userCfg.XMPSync,
	}
	ingestPipeline.SetBackupPath(initialBackupPath)
	outgestPipeline := &outgest.Pipeline{
		DB:            dbConn,
		Logger:        logger,
		ProcessedPath: config.Processed,
		ExiftoolPath:  exiftoolPath,
	}

	securityPath, _ := upload.FindSecurity()
	uploads := &uploadProvider{url: userCfg.UploadURL}
	uploads.Uploader = &upload.Uploader{
		DB:            dbConn,
		Logger:        logger,
		ProcessedPath: config.Processed,
		ExiftoolPath:  exiftoolPath,
		SecurityPath:  securityPath,
		URL:           uploads.siteURL,
	}
	uploads.configured = userCfg.UploadURL != "" && upload.ReadToken(securityPath) != ""

	// --- IPC server ---
	cs := &configSetter{pipeline: ingestPipeline, path: initialBackupPath}
	sp := &statusProvider{
		ingestPipeline:  ingestPipeline,
		outgestPipeline: outgestPipeline,
		dbConn:          dbConn,
		configSetter:    cs,
	}
	reports := &reportProvider{tracker: tracker, backupPath: cs.backupPath, ingestPipeline: ingestPipeline, dbConn: dbConn}
	ipcServer := &ipc.Server{
		SocketPath:   config.SocketPath,
		Ingest:       ingestPipeline,
		Outgest:      outgestPipeline,
		Status:       sp,
		Config:       cs,
		Reports:      reports,
		Backup:       ingestPipeline,
		Remover:      ingestPipeline,
		Uploads:      uploads,
		Pause:        &pauseController{ingestPipeline: ingestPipeline, outgestPipeline: outgestPipeline},
		Logger:       logger,
		Version:      Version,
		ReadDeadline: 5 * time.Second,
		// Same facts the startup log lines above record, but machine-readable
		// so the menu bar can show "backup disabled" without a log tail.
		Caps: ipc.Capabilities{
			SDCardWatch:    diskutilErr == nil && rclonePath != "",
			Backup:         rclonePath != "",
			ACPowerGate:    pmsetPath != "",
			LightroomCheck: pgrepPath != "",
		},
	}

	// --- XMP watcher (XMP sync only) ---
	var xmpW *xmpwatcher.Watcher
	if userCfg.XMPSync {
		xmpW = &xmpwatcher.Watcher{
			GitPath:          gitPath,
			ExiftoolPath:     exiftoolPath,
			OriginalsPath:    config.Originals,
			PmsetPath:        pmsetPath,
			PgrepPath:        pgrepPath,
			DB:               dbConn,
			Logger:           logger,
			DebounceDuration: time.Duration(config.DebounceSeconds) * time.Second,
		}
		// Ingest's own writes into originals/ must not look like Lightroom edits
		// to the XMP watcher (they would flip fresh imports to status "edited").
		ingestPipeline.OnFileWritten = xmpW.Suppress
	}

	// --- Outgest watcher ---
	outgestW := &outgestwatcher.Watcher{
		ProcessedPath:    config.Processed,
		Outgest:          outgestPipeline,
		Logger:           logger,
		DebounceDuration: time.Duration(config.DebounceSeconds) * time.Second,
	}

	// --- SD card watcher (optional) ---
	// Requires both diskutil (removable-media detection) and rclone (DCIM
	// copy) — DCIM copy shells out to `rclone copy`, so the watcher cannot
	// function without it.
	var sdcardW *sdcard.Watcher
	if diskutilErr == nil && rclonePath != "" {
		sdcardW = &sdcard.Watcher{
			DiskutilPath:  diskutilPath,
			RclonePath:    rclonePath,
			VolumesRoot:   "/Volumes",
			InboxPath:     config.Inbox,
			Runner:        ingestPipeline,
			Logger:        logger,
			DB:            dbConn,
			OriginalsPath: config.Originals,
			ReportsDir:    config.ReportsDir,
			BackupPath:    cs.backupPath,
			Activity:      tracker,
		}
		// Assigned only when non-nil: a typed-nil *Watcher in the interface
		// would pass the handler's nil check and panic on use.
		ipcServer.Card = sdcardW
		ipcServer.Ejector = sdcardW
		reports.preview = sdcardW.CurrentPreview
	}

	// --- Library check ---
	checker := &librarycheck.Checker{
		DB:            dbConn,
		Logger:        logger,
		OriginalsPath: config.Originals,
		BackupPath:    cs.backupPath,
		Paused:        ingestPipeline.Paused,
		// A card run copies and verifies without ingest's running flag, and
		// ingest runs without the tracker for a moment.
		Busy: func() bool {
			return tracker.Snapshot().Phase != activity.PhaseIdle || ingestPipeline.IngestRunning()
		},
		OnACPower: func() bool {
			ac, err := gitops.IsOnACPower(pmsetPath)
			return ac || err != nil
		},
	}
	ipcServer.Library = checker
	ipcServer.Repair = ingestPipeline

	rc := &runConfig{
		dbConn:          dbConn,
		logger:          logger,
		ingestPipeline:  ingestPipeline,
		outgestPipeline: outgestPipeline,
		ipcServer:       ipcServer,
		xmpW:            xmpW,
		outgestW:        outgestW,
		sdcardW:         sdcardW,
		checker:         checker,
		crash:           crash,
	}

	stop := make(chan struct{})
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sig
		logger.Log(logging.PrefixCore, "received signal, shutting down")
		close(stop)
	}()

	// Quick fingerprints for photos imported before they existed, so the
	// instant card preview recognises the whole library. Background and
	// best-effort: until it finishes, unrecognised photos are just copied
	// again and parked as duplicates.
	go func() {
		n, err := cardverify.BackfillQuickHashes(dbConn, stop)
		if err != nil {
			logger.Log(logging.PrefixCore, fmt.Sprintf("quick fingerprint backfill error: %v", err))
		} else if n > 0 {
			logger.Log(logging.PrefixCore, fmt.Sprintf("quick fingerprints added for %d library files", n))
		}
	}()

	return run(rc, stop)
}

// openLogger opens the log file. Lines are also echoed to stdout, for running
// the daemon in a terminal, unless stdout is the crash log: launchd points it
// there, and only crashes belong in that file.
func openLogger(logFile, crashLogPath string) (*logging.Logger, error) {
	logger, err := logging.New(logFile)
	if err != nil {
		return nil, err
	}
	if crashlog.Attach(os.Stdout, crashLogPath, "") != nil {
		logger.SetEcho(nil)
	}
	return logger, nil
}

// run starts all watchers and the IPC server and blocks until stop is closed.
// Exported for testing via runConfig injection.
func run(rc *runConfig, stop <-chan struct{}) error {
	if err := rc.ipcServer.Start(); err != nil {
		return fmt.Errorf("ipc server: %w", err)
	}
	defer rc.ipcServer.Stop()

	// The core answers now, so whatever stopped an earlier run is over.
	if moved, err := rc.crash.SetAside(); err != nil {
		rc.logger.Log(logging.PrefixCore, fmt.Sprintf("WARN could not clear the crash log: %v", err))
	} else if moved {
		rc.logger.Log(logging.PrefixCore, "an earlier run crashed — its output is in "+config.PreviousCrashLogPath)
	}

	// Left nil (never ready) when XMP sync is off, so the select below
	// simply never picks it.
	var xmpErrCh chan error
	if rc.xmpW != nil {
		xmpErrCh = make(chan error, 1)
		go func() { xmpErrCh <- rc.xmpW.Run() }()
	}

	outgestErrCh := make(chan error, 1)
	go func() { outgestErrCh <- rc.outgestW.Run() }()

	if rc.sdcardW != nil {
		go rc.sdcardW.Run(stop)
	}

	if rc.checker != nil {
		go rc.checker.Run(stop)
	}

	// A watcher returning before stop is closed means auto-commit or
	// auto-outgest silently died (fsnotify failure, unreadable directory).
	// Treat it as fatal: returning an error exits the process non-zero, and
	// launchd's KeepAlive restarts the daemon with all watchers alive again.
	// Ignoring it would leave the daemon running for weeks with a core
	// feature off and nothing but a single log line to show for it.
	var err error
	select {
	case <-stop:
	case werr := <-xmpErrCh:
		if werr == nil {
			werr = errors.New("exited unexpectedly")
		}
		err = fmt.Errorf("xmp watcher died: %w", werr)
	case werr := <-outgestErrCh:
		if werr == nil {
			werr = errors.New("exited unexpectedly")
		}
		err = fmt.Errorf("outgest watcher died: %w", werr)
	}

	if rc.xmpW != nil {
		rc.xmpW.Stop()
	}
	rc.outgestW.Stop()

	if err != nil {
		rc.logger.Log(logging.PrefixCore, err.Error()+" — exiting for launchd restart")
	}
	return err
}

// installRemote decides which git remote `install` wires up. A remote only
// matters to XMP git sync, so with sync off it is dropped with a warning
// instead of failing the install: the menu bar app passes its saved remote
// on every install, including the automatic one after an upgrade, and a
// failed install leaves the old daemon running (seen on the 0.18.1 upgrade).
func installRemote(remoteURL string, xmpSync bool) (url, warning string) {
	if remoteURL == "" || xmpSync {
		return remoteURL, ""
	}
	return "", "ignoring --remote: XMP sync is off (run `framelogd xmp-sync on` to use it)"
}
