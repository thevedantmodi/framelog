# Framelog Rewrite Roadmap — Go core + Swift menu bar

**Architecture:** one headless Go binary (`framelogd`) owns the entire pipeline — SD-card
watching, ingest, outgest, XMP/git, backup — and runs as a `launchd` `KeepAlive` agent.
A separate Swift app (`Framelog.app`) is a thin menu-bar shell with no pipeline logic; it
talks to the core over IPC and reads `catalog.db`/`framelog.log` directly for status.

This backlog is written so Phase 1–3 (Go) and Phase 4 (Swift skeleton) can run **in
parallel** once Phase 0 is done — the only hard dependency between them is the protocol
defined in FL-003.

---

## Phase 0 — Foundations

**Goal:** Decide the seams between Go and Swift *before* writing pipeline code, and avoid
re-creating the build-config mess found in the Python version.

- **FL-001 — Repo restructure for two-binary layout**
  `/core` (Go module), `/menubar` (Swift package/Xcode project), `/docs` shared.
  *Acceptance:* `go build ./core/...` and `xcodebuild -project menubar` both succeed from a
  clean checkout.

- **FL-002 — Single source of truth for version number**
  One `VERSION` file (or git tag) read by both the Go build (`-ldflags`) and the Swift
  build (`CFBundleVersion`/`CFBundleShortVersionString`).
  *Acceptance:* bumping one file changes the version reported by both binaries; no version
  string is hardcoded a second time anywhere.

- **FL-003 — `PROTOCOL.md`: define the core↔frontend contract**
  Trigger-file fields (v1 IPC), command/response shapes (v2 IPC), log line format,
  `catalog.db` schema as a frozen contract. Write this before FL-1xx/FL-4xx so both sides
  can build against it independently.
  *Acceptance:* a teammate could implement either side from this doc alone, without
  reading the other side's code.

- **FL-004 — SQLite access policy**
  `PRAGMA journal_mode=WAL`, `busy_timeout` set, core is the only writer, frontend opens
  read-only connections.
  *Acceptance:* documented in PROTOCOL.md; enforced in `db` package via a read-only DSN
  option.

- **FL-005 ✓ — CI skeleton**
  GitHub Actions: `go build && go test ./... -race` on ubuntu-latest (no exiftool,
  diskutil, pmset — the exact clean-room the injectable-binary-path pattern was built
  against). `xcodebuild test` on macOS. Both jobs run on every push and PR.

---

## Phase 1 — Go core: pipeline primitives

**Goal:** Port the leaf modules — no orchestration, no watchers, fully unit-testable in
isolation.

- **FL-101 — `config` package** — paths, supported extensions, constants.
- **FL-102 — `hasher` package** — SHA-256, chunked reads.
- **FL-103 — `db` package** — schema, `InitDB`/`InsertPhoto`/`HashExists`/`UpdateStatus`,
  WAL mode per FL-004.
  *Decision required:* either wire `UpdateStatus` into the pipeline this time (ingest →
  `raw`, export → `published`) or drop the status column entirely. Don't ship an unused
  lifecycle field again.
- **FL-104 — `exif` package** — exiftool subprocess wrapper.
  *Acceptance:* the resolved-binary lookup is injectable, so tests can fully fake exiftool
  without touching the real `PATH` or relying on it being absent/present.
- **FL-105 — `xmp` package** — sidecar writer.
  *Decision required:* are `crs:` develop-settings tags in scope for v1? If not, don't
  register the namespace.
- **FL-106 — `gitops` package** — commit/push against `originals/`.
  *Evaluate:* shell out to the `git` CLI (simplest port) vs. `go-git` (drops the external
  binary dependency). Pick one and document why in the ticket.

---

## Phase 2 — Go core: orchestration & watchers

**Goal:** Wire primitives into actual pipeline behavior; replace `on_sd_mount.sh` and the
threaded watchers from `menubar.py`.

- **FL-201 — `ingest` package** — `ImportFile`/`RunIngest`.
  *Acceptance:* GPS fields from FL-104 actually flow into the inserted record if FL-103
  decided to keep them — no more "read and discarded" data.
- **FL-202 — `outgest` package** — `OrganizeFile`/`RunOutgest`.
- **FL-203 — SD card watcher** — in-process watcher (poll `/Volumes` or use `fsnotify`)
  inside the long-running core. Eliminates the separate `WatchPaths`-triggered launchd job
  and bash script entirely — the core is already running, it can just watch.
- **FL-204 — XMP change watcher** — port `XMPHandler`'s debounce-and-commit to a goroutine
  + `time.AfterFunc`, gated on whether Lightroom is running.
- **FL-205 — Outgest watcher** — port `OutgestHandler` similarly.
- **FL-206 — Structured logging** — one logger, used everywhere, always flushed. (No
  repeat of the `print()` vs. `log()` split between `ingest.py` and `outgest.py`.)
- **FL-207 — `backup` package** — `rclone` wrapper syncing `originals/` (the deduped
  library, post-ingest) to `BACKUP_PATH`. This finally closes the gap between what the
  design doc described and what the old script actually did (which backed up the raw SD
  card pre-ingest instead). Use `rclone copy`, not `sync`, so deletions on the source side
  don't propagate to the backup.

---

## Phase 3 — IPC & launchd

**Goal:** Make the core controllable from outside and self-installing as a real agent.

- **FL-301 — v1 IPC: trigger file + poll**
  Port `.ingest_trigger` as-is — fastest path to an end-to-end working system.
- **FL-302 — v2 IPC: Unix domain socket**
  Line-delimited JSON, commands: `ingest_now`, `outgest_now`, `status`. Replace polling
  once the rest of the pipeline is stable.
- **FL-303 — Core's own launchd plist**
  Core generates and installs its own `KeepAlive` agent plist on first run (resolving the
  real executable path and home directory itself) rather than shipping a static plist with
  a hardcoded username.
- **FL-304 — Headless CLI mode**
  Core runs and logs sensibly with zero frontend attached, for debugging the pipeline
  without the menu bar in the loop at all.

---

## Phase 4 — Swift menu bar frontend

**Goal:** Thin status/control surface. No pipeline logic lives here — if you're tempted to
add any, it belongs in Phase 2 instead.

- **FL-401 — App skeleton**
  `MenuBarExtra` (or `NSStatusItem` if you need more control than SwiftUI gives you),
  `LSUIElement` set, no Dock icon. Can start as soon as FL-001 lands — doesn't need the Go
  core to exist yet.
- **FL-402 — `SMAppService` login-item registration**
  Replaces the manual `launchctl load`/`unload` dance from `firstrun.py`.
- **FL-403 — Status display**
  Read `catalog.db` read-only (photo count, last import) and tail `framelog.log` —
  Swift-side equivalents of `_photo_count()`/`_last_import()`/`_tail_log()`. Needs FL-004's
  read-only access policy and FL-103's finalized schema.
- **FL-404 — Manual controls**
  "Run Ingest Now" / "Run Outgest Now", wired to the IPC client. Start against FL-301, swap
  to FL-302 once it lands.
- **FL-405 — Native notifications**
  `UserNotifications` framework for ingest/outgest completion and backup-drive-missing
  warnings.
- **FL-406 — "Open Log File" / "Run Setup" menu items.**

---

## Phase 5 — Migration & cutover ✓ complete

**Goal:** Move off the running Python app without losing photo history or breaking
Lightroom's relationship to `originals/`.

- **FL-501 ✓ — `catalog.db` compatibility check** — cold-start test verifies schema
  creation; real-hardware ingest verified against SD card.
- **FL-502 ✓ — Side-by-side dry run** — real-hardware SD card + Lightroom XMP pipeline
  tested end-to-end. DNG XMP extraction, git commit on edit, outgest verified.
- **FL-503 ✓ — Decommission old jobs** — Python version fully replaced. No
  `com.framelog.sdcard`, no `menubar.py`, no `on_sd_mount.sh`.
- **FL-504 ✓ — Docs rewritten** — `README.md`, `PROTOCOL.md`, `ROADMAP.md`, `CLAUDE.md`
  all reflect the actual shipped architecture.

---

## Phase 6 — Polish & distribution

- **FL-601 — Codesigning + notarization** *(deferred — requires $99 Apple Developer
  account)* — app runs unsigned for personal use; Homebrew users clear quarantine with `xattr -dr com.apple.quarantine /Applications/Framelog.app`.
  Revisit when distributing publicly.

- **FL-605 ✓ — Release CI/CD** — `.github/workflows/release.yml` triggers on `v*` tags,
  builds Go + Swift (unsigned) on `macos-latest`, bundles `framelogd` into the app,
  creates DMG, opens a GitHub Release with the DMG attached and sha256 in the notes.
  Process: bump `VERSION`, commit, `git tag vX.Y.Z && git push origin vX.Y.Z`.
  See `docs/RELEASE_RUNBOOK.md`.

- **FL-602 ✓ — Single version number end-to-end** — root `VERSION` file drives both
  `framelogd --version` (via `-ldflags "-X main.Version=$(cat VERSION)"`) and
  `CFBundleShortVersionString` (via `xcodebuild MARKETING_VERSION=$(VERSION)`). Bump
  `VERSION`, run `make release`, done.

- **FL-603 ✓ — Installer** — `framelogd` bundled inside `Framelog.app/Contents/MacOS/`.
  `make release` builds Go + Swift, copies binary into bundle, wraps in DMG.
  "Install Core…" button in the menu bar runs the bundled `framelogd install`.
  Distribution: GitHub Releases DMG + Homebrew tap (`homebrew/framelog.rb`).
  Install: `brew tap thevedantmodi/framelog && brew install --cask framelog`, then `xattr -dr com.apple.quarantine /Applications/Framelog.app`.

- **FL-604 ✓ — Crash/restart policy** — `KeepAlive=true` in launchd plist; crash output
  goes to `~/Library/Logs/Framelog/crash.log`. Menu bar uses a POSIX socket ping to
  distinguish four states: never installed / restarting (launchd recovering) / no photos /
  normal. See `PROTOCOL.md §4`.

## Phase 7 — Card safety & reporting ✓

- **FL-701 ✓ — End-to-end card verification** — `core/cardverify` re-reads every media
  file on the card, SHA-256s it, and proves it exists intact in `originals/` and on the
  backup drive. One `safe_to_format` verdict per card, stored in `card_reports` /
  `card_report_files`, with a plain-text receipt in `~/Photos/reports/`. Runs after
  every card import and on demand (`verify_card`). See `PROTOCOL.md §10`.
- **FL-702 ✓ — Backup failure reporting** — every attempt recorded in `backup_runs`;
  rclone per-file errors captured and explained in plain English
  (`rclonerun.Explain`); failed/pending backups retried by the next ingest and by
  `backup_now` ("Retry Backup").
- **FL-703 ✓ — Live status** — `core/activity` tracker reports copy / import / backup /
  verify progress in `status`; the menu bar polls every 2 s while busy.
- **FL-704 ✓ — Menu bar reporting** — card verdict + details submenu, Verify Card Now,
  Retry Backup, card and backup-failure notifications.
- **FL-705 ✓ — Sony HEIF** — `.hif` imported (α7C II and other Sony bodies).
- **FL-706 ✓ — Instant card preview** — quick hash (size + first/last 64 KiB) shows
  "N new · M already imported" seconds after insertion; only new files are copied.
  Full-hash verification still decides the verdict and catches a wrong quick match.
  See `PROTOCOL.md §11`.
- **FL-708 ✓ — End-to-end simulator** — `core/sim` + `make sim`: the real pipeline
  against a generated α7C II card with fake macOS tools, nine narrated scenarios,
  also run in CI as `go test ./sim`.
- **FL-707 ✓ — Configurable file types** — known camera types (all on by default) can be
  switched off; custom extensions can be added; switched-off types are "ignored" on the
  card report. `set_import_types`, `PROTOCOL.md §12`.

### Pending (FL-404 follow-up)

- **Socket migration for Swift buttons** — "Run Ingest Now" / "Run Outgest Now" currently
  touch trigger files (v1 IPC). Should send `{"command":"ingest_now"}` /
  `{"command":"outgest_now"}` over the socket. Once done, both trigger files can be
  retired from `PROTOCOL.md §2`.

---

## Phase 8 — Own the storage engine (planned)

**Goal:** Replace the external tools that do framelog's hardest work (`git` for edit
history, `rclone` for backup, `exiftool` for metadata) with code framelog owns, so the
core is a storage engine rather than a coordinator of subprocesses. Measure everything.

**Rules for this phase:**
- **One dependency at a time, behind the existing package boundary.** `gitops`, `backup`
  and `exif` already isolate their tools; swap the implementation, keep the callers.
  Never a from-scratch rewrite: framelog keeps running on real cards throughout.
- **Stay in Go.** A language change is not the point.
- **Keep every guarantee that exists today.** Backups stay immutable (a rewritten or
  deleted original must never propagate — see CLAUDE.md, `rclone copy --immutable`).
  The card verdict stays a byte-level proof. XMP history stays opt-in (`xmp_sync`).
- **Write each piece by hand,** well enough to explain every design decision.
- Each ticket ends with a benchmark and a write-up.

- **FL-801 — Content-addressed object store** *(replaces `git` for XMP history)*
  Objects keyed by SHA-256 (already computed at ingest), snapshots as Merkle trees,
  content-defined chunking (FastCDC) for dedup, GC for old XMP versions.
  *Acceptance:* every operation the git history supports today (commit on edit, view
  and restore a past version, push to a remote) works without the git binary; a
  migration imports existing `originals/.git` history; `PROTOCOL.md §6` updated.

- **FL-802 — Verified incremental backup on the store** *(replaces `rclone`)*
  Copy only objects the backup lacks, resume after an unplug, never overwrite or delete
  an object on the backup, compare snapshot root hashes at the end.
  *Acceptance:* a pulled-drive scenario in `core/sim` resumes without recopying finished
  objects; immutability conflicts still count as `files_kept`; backup time before/after
  recorded.

- **FL-803 — Crash-safe ingest**
  Each card import is a transaction: journal → copy → `fsync` → atomic rename → SQLite
  commit, with recovery on daemon restart.
  *Acceptance:* fault-injection tests `kill -9` the daemon at every step and prove no
  file is lost, duplicated or half-written; extends the existing invariant tests.

- **FL-804 — Native metadata parsing** *(replaces `exiftool`)*
  Parse TIFF/EXIF/ARW/HEIF headers and XMP in Go for the fields framelog uses (capture
  time, offset, camera body). The XAVC `nrtmeta` sidecar override stays.
  *Acceptance:* matches exiftool's output on a corpus of real files from every supported
  type; `exiftool` drops from the required dependencies in the README and the cask.

- **FL-805 — Measure the pipeline**
  Import throughput vs. the card's raw read speed, parallel hashing workers, verify and
  backup times before and after each Phase 8 ticket.
  *Acceptance:* a `make bench` target and a results table in `docs/`.

**Suggested order:** FL-805 first (a baseline to beat) → FL-803 → FL-801 → FL-802 → FL-804.

---

## Definition of Done (applies to every ticket)

- [ ] No new external dependency is added without checking it's actually used (the
      Python version shipped an unused `crs:` namespace and an unused `status` lifecycle —
      don't repeat that).
- [ ] Tests don't depend on a real external binary (`exiftool`, `git`, `rclone`) being
      present unless that's specifically what the test is checking.
- [ ] Any change to the core↔frontend contract is reflected in `PROTOCOL.md` in the same
      PR, not a follow-up.
- [ ] Any change to installed architecture (new launchd job, new file location) is
      reflected in `README.md` in the same PR.

## Suggested sequencing

```
Phase 0 ──────────────────────────────────────────┐
   │                                               │
   ▼                                               ▼
Phase 1 (Go primitives) ──► Phase 2 (orchestration)   Phase 4 (Swift skeleton: FL-401/402)
   │                              │                       │
   └──────────► Phase 3 (IPC) ◄───┘                       │
                     │                                    │
                     └────────────► FL-403/404 ◄───────────┘
                                          │
                                    Phase 5 ──► Phase 6
```

Phase 4's FL-401/402 don't need the Go core at all and can start the same day as Phase 1.
Everything else funnels through the IPC contract from FL-003/FL-301/FL-302.
