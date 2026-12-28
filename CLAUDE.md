# CLAUDE.md — Context for AI assistants working on Framelog

## What this project is

A macOS photo pipeline rewritten from Python into a Go daemon (`framelogd`)
and a Swift menu bar app (`Framelog.app`). The Python predecessor is fully
decommissioned. There are no `src/framelog/` Python files, no `menubar.py`,
no `on_sd_mount.sh`. When you encounter references to those, they are
historical — do not restore them.

## Repo layout

```
core/         Go module (github.com/thevedantmodi/framelog/core)
  cmd/framelogd/    main package: run/install/uninstall/--version
  activity/         live progress tracker (phase/done/total) read by status
  backup/           rclone wrapper; IsDriveMounted; DestDir; dated catalog
                    snapshots on the backup drive (catalog.go)
  cardverify/       end-to-end "safe to format" check, instant card preview,
                    quick-hash backfill, plain-text receipts
  crashlog/         keeps launchd's crash.log to the last crash only
  config/           all paths and constants (single source of truth);
                    filetypes.go = runtime-settable import types
  db/               SQLite schema + queries
  exif/             exiftool subprocess wrapper
  gitops/           git CLI wrapper; pmset AC-power check
  hasher/           SHA-256
  ingest/           RunIngest; concurrency guard (TryAcquire/Release);
                    remove.go moves photos to the Trash; repair.go replaces
                    damaged copies
  librarycheck/     background re-read of the library and backup (bit rot)
  ipc/              Unix socket server; one JSON command per connection
  launchd/          plist generation; Install/Uninstall
  logging/          structured logger (PREFIX, fsync on every write)
  nrtmeta/          Sony NonRealTimeMeta XML sidecar parser (XAVC clips)
  outgest/          RunOutgest; concurrency guard
  outgestwatcher/   fsnotify watcher for processed/; debounce
  rclonerun/        shared rclone JSON-log runner; per-file errors; Explain
  sim/              end-to-end simulator: fake card + fake tools, real pipeline
  cmd/framelog-sim/ CLI for sim (make sim)
  sdcard/           /Volumes watcher; diskutil check; DCIM + XAVC CLIP copy;
                    copy → ingest → verify card run; VerifyMounted
  upload/           sends processed/web exports to Photo Maps as drafts
                    (PROTOCOL.md §16). The wire contract belongs to the
                    photo-maps repo; testdata/contract/ is a copy, refreshed
                    with scripts/sync-contract.sh
  xmp/              sidecar writer
  xmpwatcher/       fsnotify watcher for originals/; debounce+commit
menubar/      Xcode project; Swift menu bar app
  PanelState.swift    what the panel says (pure, unit-tested)
  PanelController.swift  menu bar icon + floating panel (not MenuBarExtra:
                      that always closes on a click elsewhere)
  LibraryCount.swift, Removal.swift   photo count; Remove photos
  LibraryCheck.swift, UpdateCheck.swift   library check page; update notice
  ContentView, CardPages, SettingsPages, DialView, PanelStyle   the drawing
  DemoStatus.swift    Debug-only fake core: -FramelogDemo YES
                      [-FramelogDemoState safe] [-FramelogDemoWindow YES]
docs/         PROTOCOL.md (frozen contract), ROADMAP.md, PHASE5_RUNBOOK.md
              RESTORE_CATALOG.md (user guide), DEVELOPING.md (build, sim); keep
              README.md short and for users, details go in these
```

## The three contracts you must not break

1. **`docs/PROTOCOL.md`** — the only thing Go and Swift need to agree on.
   Any change to IPC shapes, log format, or DB schema
   must be reflected here in the same commit. Do not let the doc drift.

2. **Injectable binary paths** — no package calls `exec.LookPath` inside a
   function that does real work. `FindExiftool`/`FindGit`/`FindDiskutil`/etc.
   return paths; action functions (`ReadExif`, `Commit`, `IsRemovableMedia`)
   accept paths as parameters. Tests inject fake shell scripts. Never break
   this pattern — CI runs on ubuntu-latest where diskutil/pmset/pgrep do not
   exist.

3. **`config` is the single source of truth for paths.** Nothing is
   hardcoded a second time in any other package. The one exception is launchd's
   `CrashLogPath` (derived from homeDir at template-render time, not from
   `config.CrashLogPath`). It is separate from `config.LogFile`, which the
   logger writes itself: `CrashLogPath` captures only panics, the error the
   daemon exits with, and pre-logger failures. A test
   asserts this invariant (`TestGeneratePlist_UsesCrashLogPathNotLogFile`).

## Build and test

```bash
cd core

# Build (no version stamp):
go build -o framelogd ./cmd/framelogd

# Build (with version stamp for release):
go build -ldflags "-X main.Version=$(cat ../VERSION)" -o framelogd ./cmd/framelogd

# Test everything under the race detector:
go test ./... -race

# Test a single package verbosely:
go test ./ipc/... -race -v

# See the whole pipeline work end to end, no SD card needed (narrated):
make sim                      # or: go run ./cmd/framelog-sim -v
```

`core/sim` drives the real watcher → preview → copy → ingest → backup →
verify path and the IPC socket against a generated Sony card in a sandbox,
with fake diskutil/exiftool/rclone/pmset (`-real-rclone` for the installed
one). Its scenarios also run as `go test ./sim` in CI. When you change card,
backup or verification behaviour, add or update a scenario in
`core/sim/scenarios.go` — it is the closest thing to inserting a real card.

## Releasing a new version (bump → GitHub Release → Homebrew)

**Merging picks the version; `make publish` on the user's Mac makes it public.**
`auto-release.yml` reads the titles of the PRs merged since the last tag:
`fix:`/`perf:` = patch, `feat:` = minor, other types = no version. It runs the Go
tests, bumps `VERSION` and tags, and stops there. So the PR title is a release
decision. GitHub builds a release only when `release.yml` is started by hand
(Actions → Release → Run workflow), for when the user is away from the Mac.
`swift-tests.yml` runs the Swift tests on PRs that touch the app, and both ways of
publishing run them again; `make test-swift` is the quick way locally. Add the
`no-release` label to hold a PR back (it ships with the next version). A breaking
change (`feat!:`) blocks automatic versions until it is released by hand. Full
details: `docs/RELEASE_RUNBOOK.md`.

Releasing by hand:

```bash
git checkout main && git pull        # merge feature PRs first
make test                            # Go + Swift; fails if either does
make bump                            # prompts for the new version
make publish                         # builds it and makes it public
```

`make bump` writes `VERSION`, commits `Bump version to X` (the one commit
message exempt from Conventional Commits), tags `vX`, then pushes `main`
and the tag. `make publish` (`scripts/publish.sh`) then tests and builds
`framelogd` + `Framelog.app` stamped with `VERSION`, makes the DMG, asks, opens
the GitHub Release, and rewrites `version`/`sha256` in the
`thevedantmodi/homebrew-framelog` tap. `DRY_RUN=1` publishes nothing.

- `release.yml` does the same steps on GitHub (its tap update needs the
  `TAP_TOKEN` secret), so change both together.
- **Run `make bump` from `main` only.** It commits and tags the *current* branch but
  pushes local `main` — from a feature branch the release is built from
  unmerged code that `origin/main` never gets.
- **Never run `make bump` or `make publish`, or start `release.yml`, without an
  explicit go-ahead** — a release is public and hard to undo.
- Versioning: patch = fix, minor = new feature, major = breaking protocol
  or schema change.
- Any cask change other than version/sha256 (dependency, `zap` path) must be
  made by hand in both the tap and `homebrew/framelog.rb`.

Check it landed: the tap has a `framelog X` commit, then on a machine with
it installed: quit Framelog, `brew update && brew upgrade --cask framelog`,
`xattr -dr com.apple.quarantine /Applications/Framelog.app`, reopen. The new app sees `daemon_version` ≠ its bundle version and
reinstalls the core itself. (Homebrew dropped `--no-quarantine`; clearing
the attribute by hand replaces it.)

## Key design decisions (don't re-litigate without reading the rationale)

**`status` handler must never share a lock with `ingest_now`/`outgest_now`.**
The `StatusProvider` interface reads only the mutex-guarded `running` bool and
two fast DB queries. A slow ingest must not make the core look unreachable to
a polling status client.

**`run(rc *runConfig, stop <-chan struct{}) error`** is the testable core of
the daemon. `mainRun()` does binary resolution + workspace init + DB open +
wiring, then calls `run()`. Tests build their own `runConfig` with fake
binaries and call `run()` directly. Never collapse these two functions.

**`initWorkspace`** creates `inbox/`, `originals/`, `processed/`, and — only
with XMP sync on — runs `git init originals/` on first start. Idempotent —
safe on every startup. It is called from `mainRun()` after the logger is open
so errors are logged.

**XMP sync is opt-in (`xmp_sync` in user config, default off).** It gates
ingest's sidecar writes, ingest's git commit/push, the XMP watcher, and the
git repo setup. Off is the default because sidecars override the photo's own
metadata in apps like Photomator. `framelogd xmp-sync on|off` sets it
(restart to apply); `framelogd clean-xmp` deletes existing sidecars, keeping
`.git/`. See PROTOCOL.md §6.

**The socket is the only IPC.** The old `.ingest_trigger` / `.outgest_trigger`
files are retired (PROTOCOL.md §2) — do not restore them.

**KeepAlive + CrashLogPath:** The launchd plist sets `KeepAlive=true`. If
the daemon panics, launchd restarts it. The panic output goes to
`~/Library/Logs/Framelog/crash.log`, not to `~/Photos/framelog.log`. In
normal operation `crash.log` is empty — anything in it is a real signal. Two
things keep it so, both in the daemon rather than the plist: the logger stops
echoing to stdout when stdout *is* `crash.log` (a run in a terminal still
echoes), and `crashlog.SetAside` moves crash output to `crash.previous.log`
once the socket answers, and again just before the daemon exits with a new
reason. The app shows `crash.log` as the reason the core is down, so an old
crash left there would be blamed for every later stop. Empty the file in
place, never rename it: launchd's open descriptors would follow the rename.

## Unix socket path length limit

macOS caps Unix domain socket paths at 104 bytes. Tests that create socket
files must use `os.MkdirTemp("", "prefix*")` (short paths under `/tmp`) rather
than `t.TempDir()` (which produces long paths under the test cache). See
`core/ipc/ipc_test.go:shortTempDir`. Violations surface as
`bind: invalid argument` at runtime.

## Things that look wrong but are intentional

- `backup.Sync` calls `rclone copy --immutable`, not `rclone sync`.
  Deliberate: a bad delete on the source must never propagate to the
  backup, and neither may a rewrite — apps that save metadata into JPGs
  rewrote 159 library originals once, and a plain copy then replaced the
  backup's camera originals too. Immutable conflicts are counted as
  `files_kept` (a warning), not failures, so they don't trigger the
  pending-backup retry loop. `--modify-window 1s` must stay: exFAT rounds
  file times, and without it every backup re-hashes the whole library.
- A failed catalog snapshot is only a warning (log, `backup.catalog_error`,
  panel): it never changes the photo
  backup's outcome, `pending`, or a card's verdict. Pruning keeps the newest
  10 but never deletes a snapshot listing more photos than the new one, so an
  emptied catalog can't push out the good copy (after a removal, §14, that only
  means a few extra old ones). Snapshots use their own
  read-only connection because the daemon's pool has one connection and
  `status` needs it. See PROTOCOL.md §13.
- Ingest never writes to a library file's real name: copy to
  `config.PartialName`, sync, rename, sync the folder, then insert, then delete
  the inbox source (the clip's XML before the clip, so a crash can't orphan it).
  Leftovers are deleted only if `config.IsPartialName` accepts the whole name.
- `ingest.RemovePhotos` (`remove.go`) is the only thing that takes photos out of
  the library. Only it and `ingest.RepairPhotos` touch the backup's photos. It moves them to
  the Trash with macOS's `trash`, never deletes. The order is fixed: backup copy,
  catalog row, library file. It judges success by whether the file is gone, not by
  exit codes, and re-checks that the drive is still mounted, because every file on
  an unplugged drive looks gone. See PROTOCOL.md §14.
- The library check calls a wrong file "damaged" only if nothing has touched it
  (mtime, and ctime in the library) since it was last checked or imported. Apps that rewrite library JPGs are normal, and
  repairing those would undo the user's edits. It doesn't read the backup drive
  unasked until it has been connected for 30 minutes, because an open file stops
  macOS from ejecting it. `RepairPhotos` renames the damaged file aside before
  the good one takes its name, and trashes it last. See PROTOCOL.md §15.
- `rclonerun.Run` always passes `--inplace=false`, which rclone before 1.63
  rejects. Deliberate: a killed in-place copy leaves a truncated file under its
  real name, and on the backup `--immutable` would then keep it forever.
- A backup is pending when a photo is newer than the last good backup, not only
  after a recorded failure: a killed daemon records nothing.
- `core/ingest/crash_test.go` SIGKILLs a re-executed test binary at each step of
  an import. Children are killed by exact pid only. `copyData`/`removeFile` in
  `ingest.go` are variables solely so those tests can stop inside them.
- `outgestwatcher` watches `processed/` and `config.ExportDirs` (`web/`, `full/`,
  `print/`), never deeper. Deliberate: `YYYY/MM/` folders created by a prior outgest run
  must not trigger a re-scan of already-organised files.
- File types live in `config/filetypes.go` behind accessors, not a map: the
  import set is user-settable at runtime (`set_import_types`), so read it with
  `config.IsImportable` / `config.ImportExtensions()`, never cache it.
  `outgest`/`outgestwatcher` use `config.IsOutgestExtension`, which is every
  known type + every imported type + export-only types (just PNG). PNG
  exports are filed but never imported; working files (`.psb`/`.psd`/`.jxl`)
  stay out because outgest sets `status="published"` and they share the
  export's hash8 prefix. Tests in `core/config/config_test.go` pin this.
- Every `KnownMediaTypes` entry defaults to imported. Deliberate: a known
  type the user switched off is "ignored" (doesn't block safe-to-format), so a
  type that started off would be dropped without the user ever choosing.
- The card preview uses a quick hash (size + first/last 64 KiB) and decides
  what gets copied, but never the verdict — full SHA-256 verification does.
  A wrong quick match is caught by verification and the skipped files are
  copied in the same run. See PROTOCOL.md §11.
- Settings are persisted with `config.UpdateUserConfig` (read-modify-write),
  never `WriteUserConfig` with a fresh struct, so one setting can't reset
  another.
- Sony XAVC clips are read from `PRIVATE/M4ROOT/CLIP/`, not `DCIM/`, and their
  `C####M01.XML` sidecar overrides exiftool for capture date and camera model.
  Deliberate: the MP4 container stores only a UTC `CreateDate` with no offset,
  which files an evening shoot under the next day, and names no camera body.
  The sidecar is copied next to the imported clip (`.gitignore` tracks only
  `*.xmp`, so it stays untracked) and deleted from `inbox/` with the clip —
  nothing else in the pipeline collects `.xml`, so one left behind is stuck.
- The XMP watcher skips `.git/` during its initial walk. Deliberate: watching
  git internals would leak fsnotify watches on every commit the watcher itself
  makes.
- `xmpwatcher.Watcher.Stop` blocks until a running debounced commit finishes
  and cancels one that has not fired. Deliberate: exiting mid-commit can leave
  `.git/index.lock` behind, and in tests the commit otherwise races
  `t.TempDir` cleanup (a past source of flaky CI).
- `ErrIngestAlreadyRunning` / `ErrOutgestAlreadyRunning` error strings match
  the wire JSON `"error"` field exactly (`"ingest_already_running"` /
  `"outgest_already_running"`). The IPC handler uses `err.Error()` directly as
  the JSON value — no mapping table.
- Card verification re-reads card files and re-hashes the library and
  backup copies instead of trusting rclone's exit code, the inbox copy, or
  the catalog. Deliberate: the whole point is a verdict the user can format
  on. It looks files up by content hash, so it is indifferent to how a file
  reached the library. The manual `verify_card` is always full; the
  automatic check after a card run skips files the last check of the same
  card verified (same path, size and quick fingerprint) and size-checks
  their copies, unless a copy's mtime or ctime moved since that check (an
  app edited it) — re-reading an 80 GB card for 7 GB of new shots took 11
  minutes. See PROTOCOL.md §10 "Full vs. incremental".
- A configured-but-unplugged backup drive makes the card verdict "don't
  format", while no backup configured at all is only a note. Deliberate:
  a configured backup means the user asked for two copies, and only one is
  provable. `unhandled` file types on the card also block — formatting
  would silently destroy them.
- `.hif` is a known (default-on) type: Sony bodies (incl. the α7C II) name
  HEIF stills `.HIF`, not `.HEIC`. Without it a HEIF card would never be
  imported and the verifier would flag every still as unhandled.
- Ingest retries a pending backup (failed / drive missing / destination
  changed) even when nothing new was imported, and records every attempt
  in `backup_runs`. `RunBackup` shares ingest's running flag so a backup
  never overlaps an import.
- The launchd plist is re-generated on every `framelogd install`, not cached.
  This ensures the plist always references the current executable path even if
  you moved or rebuilt the binary.

## What's not done yet (Phase 6)

- **FL-601 codesigning/notarization:** deferred — requires a $99 Apple
  Developer account. App runs unsigned; after a Homebrew install
  or upgrade, clear quarantine with `xattr -dr com.apple.quarantine /Applications/Framelog.app`.

Phase 5 (migration/cutover) and the rest of Phase 6 (FL-602/603/604/605 —
version stamping, installer DMG, crash/restart policy, release CI) are done.
See `docs/ROADMAP.md` for the authoritative status.
