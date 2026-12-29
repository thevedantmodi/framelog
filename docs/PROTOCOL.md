# PROTOCOL.md — Framelog core ↔ frontend contract

The only thing the Go core and the Swift menu bar need to agree on. Either side is
buildable from this document alone without reading the other side's source. Any change
to the contract must be reflected here in the same commit — this is part of the
Definition of Done for every ticket.

**Status: implemented and tested.** All sections below describe the current shipped
behaviour, not a design draft.

---

## 1. `catalog.db` schema (core writes, frontend reads read-only)

```sql
CREATE TABLE IF NOT EXISTS photos (
    hash              TEXT PRIMARY KEY,
    original_filename TEXT,
    imported_path     TEXT,
    camera_model      TEXT,
    capture_date      TEXT,
    import_timestamp  TEXT,     -- ISO 8601, UTC
    gps_lat           REAL,
    gps_lon           REAL,
    status            TEXT DEFAULT 'raw',  -- raw | edited | published
    quick_hash        TEXT     -- SHA-256 of size + first/last 64 KiB; see §11.
                               -- NULL = not computed yet, '' = file unreadable
);
CREATE INDEX IF NOT EXISTS idx_photos_quick_hash ON photos(quick_hash);

-- One row per export uploaded to Photo Maps (see §16), so it isn't sent twice.
CREATE TABLE IF NOT EXISTS uploads (
    sha256         TEXT PRIMARY KEY,   -- of the export, as it was on disk
    friendly_name  TEXT,               -- the photo's link on the site
    uploaded_at    TEXT                -- ISO 8601, UTC
);

-- One row per end-to-end SD card verification (see §10).
CREATE TABLE IF NOT EXISTS card_reports (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    volume_name      TEXT,     -- e.g. "Untitled" (Sony's default)
    volume_uuid      TEXT,     -- diskutil "Volume UUID"; changes on every format
    started_at       TEXT,     -- ISO 8601, UTC
    finished_at      TEXT,
    files_total      INTEGER,  -- importable media files on the card
    bytes_total      INTEGER,
    files_verified   INTEGER,
    files_problem    INTEGER,  -- listed files that are neither "verified" nor "ignored"
    files_ignored    INTEGER,  -- known types switched off in File Types (§12)
    files_new        INTEGER,  -- verified, imported during this card session
    files_existing   INTEGER,  -- verified, already in the library beforehand
    files_reused     INTEGER,  -- verified by size + fingerprint, unchanged since the card's last check (§10); 0 = full check
    file_types       TEXT,     -- "ARW 312 · JPG 312 · MP4 4"
    camera_models    TEXT,     -- comma-separated
    capture_first    TEXT,     -- exiftool layout "YYYY:MM:DD HH:MM:SS"
    capture_last     TEXT,
    backup_state     TEXT,     -- verified | not_configured | drive_missing | incomplete
    safe_to_format   INTEGER,  -- 0/1, the verdict
    problems         TEXT,     -- newline-separated human-readable sentences
    report_path      TEXT      -- plain-text receipt in ~/Photos/reports/
);

CREATE TABLE IF NOT EXISTS card_report_files (
    report_id     INTEGER REFERENCES card_reports(id),
    card_path     TEXT,   -- relative to the volume root
    size          INTEGER,
    hash          TEXT,   -- SHA-256 of the bytes on the card
    library_path  TEXT,
    backup_path   TEXT,
    state         TEXT,   -- see §10 file states
    detail        TEXT
);

-- One row per backup attempt (after ingest, or backup_now).
CREATE TABLE IF NOT EXISTS backup_runs (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    started_at    TEXT,
    finished_at   TEXT,
    destination   TEXT,     -- backup root; copies live in <destination>/originals/
    outcome       TEXT,     -- ok | failed | drive_missing | rclone_missing
    files_copied  INTEGER,
    files_failed  INTEGER,  -- distinct files rclone reported errors for (not counting files_kept)
    files_kept    INTEGER,  -- library files changed since backed up; backup kept the earlier version
    error         TEXT,     -- human-readable explanation, "" on success
    catalog_error TEXT      -- why the catalog snapshot after it failed (§13); "" = saved, NULL = not tried
);

-- The last library check of each copy of each photo (§15).
CREATE TABLE IF NOT EXISTS copy_checks (
    hash        TEXT,     -- photos.hash
    place       TEXT,     -- "library", or the backup folder <destination>/originals
    checked_at  TEXT,     -- ISO 8601, UTC
    state       TEXT,     -- ok | damaged | changed | missing
    due         INTEGER DEFAULT 0,  -- 1 = the user asked for it to be checked now
    PRIMARY KEY (hash, place)
);
```

- Core opens with `PRAGMA journal_mode=WAL;` and `busy_timeout=2000`.
- Frontend opens read-only using the `immutable=1` URI parameter
  (`file:<path>?immutable=1`) to avoid needing write access for the WAL `-shm` file.
  Frontend never writes to this file. `immutable=1` also skips the write-ahead log, so
  this reading can miss the newest imports. The frontend uses it for the photo count only
  until the core has answered `status` once; after that `photo_count` / `last_import` from
  `status` are what it shows.
- `status` lifecycle:
  - `raw` — set on ingest insert.
  - `edited` — set by the XMP watcher when it commits a sidecar change for that file's
    `hash8` prefix (real signal: Lightroom wrote to the file). XMP sync only (§6) —
    with it off nothing sets `edited`, so files go `raw` → `published`.
  - `published` — set by outgest when a file with a matching `hash8` prefix moves through
    `processed/`. Matching is by embedded filename stem, not re-hashing.

## 2. v1 IPC — trigger files (retired)

Until 0.20.0 the "Run Ingest Now" / "Run Outgest Now" buttons created
`~/Photos/.ingest_trigger` / `~/Photos/.outgest_trigger`, which the core polled for and
deleted. Both are retired: the buttons send `ingest_now` / `outgest_now` (§3) and the
core ignores these files.

## 3. v2 IPC — Unix domain socket (primary, implemented)

**Path:** `~/Library/Application Support/Framelog/framelog.sock`

**Transport:** line-delimited JSON. One connection per request — dial, write one JSON line
+ `\n`, read one JSON line response, close. Not a persistent connection. A core restart
never leaves the frontend holding a dead connection.

**Connection semantics:**
- Frontend dial timeout: 2 seconds.
- No response / connection refused / socket file absent → core unreachable (see §4).
- Server-side `ReadDeadline`: 5 seconds. Silent clients are dropped after this window.
  This deadline covers only reading the request. `ingest_now` / `outgest_now` run the
  pipeline synchronously and reply when it finishes — potentially minutes later. Clients
  must not apply the 2-second dial timeout to the response read; read until newline or
  connection close.
- Socket permissions: 0600 (user-only). Stale socket files from unclean shutdowns are
  removed automatically on server startup.
- Every response includes `"protocol_version": 1` for forward-compatibility detection.

**Requests:**

```json
{"command": "ingest_now"}
{"command": "outgest_now"}
{"command": "status"}
{"command": "set_backup_path", "path": "/Volumes/MyBackupDrive"}
{"command": "pause"}
{"command": "resume"}
{"command": "verify_card"}
{"command": "backup_now"}
{"command": "card_history"}
{"command": "card_report", "id": 12}
{"command": "set_import_types", "types": [".arw", ".hif", ".mp4"]}
{"command": "set_import_types", "types": null}
{"command": "remove_photos", "paths": ["/Users/me/Photos/originals/2026/05/13"], "dry_run": true}
{"command": "remove_photos", "paths": ["…"], "from_backup": true, "expected": 799}
{"command": "eject_card", "volume": "Untitled"}
{"command": "check_library"}
{"command": "check_library", "stop": true}
{"command": "library_report"}
{"command": "repair_photos", "expected": 2}
{"command": "set_upload_config", "url": "https://photos.example.com", "token": "…"}
{"command": "upload_photos", "dry_run": true, "paths": ["/Users/me/Photos/processed/web/2026/11"]}
{"command": "upload_photos", "files": [{"path": "…/a.jpg", "action": "new", "friendly_name": "a"}]}
```

`eject_card` ejects the camera card with that volume name (`diskutil eject`), replying
`{"ok": true}` once it can be pulled out. Errors: `no_card` (no removable camera card of that
name, so it can't eject the backup drive), `card_busy` (being copied or checked),
`eject_failed` (macOS refused, usually because another app has a file on it open),
`verify_unavailable` (SD card watcher disabled). Works while paused.

`check_library`, `library_report` and `repair_photos` belong to the library check; see §15.

`set_upload_config` and `upload_photos` send web exports to Photo Maps; see §16.

`remove_photos` moves library photos to the Trash; see §14.

`set_import_types` replaces the set of file types imported from cards (§12) and
persists it in `framelog_config.json` (`"import_types"`). `null` or a missing `types`
restores the defaults (stored as "never chosen"); `[]` is rejected. Extensions are
case-insensitive, with or without the dot. Reply: `{"ok": true, "file_types": […]}` (same
shape as in `status`), or `invalid_file_type` for an empty list, a malformed extension, or
a never-importable type (`.xml`, `.xmp`, `.png`). Applies immediately, no restart.

`verify_card` re-runs the §10 end-to-end check on the currently mounted
camera card — no copy, no import — and replies when it finishes (as long as
re-reading the card takes). Read-only, so it is allowed while paused. Use it
after reconnecting the backup drive, or right before formatting.

`card_history` returns the last 10 card reports, newest first, for the panel's Recent
cards list: `{"ok": true, "cards": [ …same shape as last_card… ]}`. `cards` is always an
array (`[]` before the first card). Errors: `internal_error`. Read-only; allowed while
paused. Older daemons answer `unknown_command`; treat that as no history.

`card_report` returns one report with every file on it, for the receipt shown in the
panel: `{"ok": true, "card": {…same shape as last_card…}, "library_verified": 412,
"backup_verified": 412, "files": [{"path": "DCIM/100MSDCF/DSC00001.ARW", "size": 41200000,
"state": "verified", "library": "/Users/me/Photos/originals/…", "detail": ""}, …]}`.
`files` is always an array, problem files first (states: §10; `detail` says what is wrong).
The two tallies match the text receipt; `backup_verified` is 0 when no backup drive was
checked (`backup_state` says why). The reply grows with the card (about 200 bytes per
file), so read until newline. Errors: `no_report` (unknown id), `internal_error`.
Read-only; allowed while paused. Older daemons answer `unknown_command`; fall back to
opening `report_path`.

`backup_now` copies `originals/` to the configured backup drive now (the
"Retry Backup" action). It shares ingest's running flag, so it returns
`ingest_already_running` during an import and `ingest_paused` while paused.
A completed attempt is `ok: true` whatever its outcome — the outcome is in
`outcome` / `backup_error`, and is also recorded in `backup_runs`. It also saves a
catalog snapshot (§13), whose own failure is only logged and never part of the reply.

**Automatic backup retry:** after every ingest, the backup runs if anything
was imported **or** a backup is pending (the last attempt failed, the drive
was missing, or the destination changed since the last success) — a failed
backup is retried by the next ingest instead of waiting for new photos. A backup is also
pending when a photo was imported after the last successful backup started: a daemon
killed before or during a backup records no `backup_runs` row, and this is how the restarted
one knows the drive is behind.

`set_backup_path` with an empty `"path"` disables backup. The core persists the
value to `~/Library/Application Support/Framelog/framelog_config.json` and
applies it to the running pipeline immediately — no daemon restart needed. On
startup, the persisted value takes precedence over `FRAMELOG_BACKUP_PATH`.

`pause` / `resume` are a single global toggle covering ingest **and** outgest
together — there is no separate "pause ingest only" mode. While paused:
- `ingest_now` / `outgest_now` return `ingest_paused` / `outgest_paused` instead
  of running.
- The SD card watcher does not copy card contents (`DCIM/`,
  `PRIVATE/M4ROOT/CLIP/`) or mark the card processed;
  it re-checks the card on every poll tick until resumed, so no physical
  unmount/remount is needed to retry.
- The XMP-triggered outgest watcher (`outgestwatcher`) still logs the fsnotify
  event but skips the run; a later export/manual `outgest_now` after resume
  picks up any files left in `processed/`.

Pause state is in-memory only — it resets to unpaused on every daemon restart
(including a `launchd` `KeepAlive` crash-restart).

**Responses:**

```json
{"protocol_version": 1, "ok": true, "imported": 3, "skipped": 1, "failed": 0}
{"protocol_version": 1, "ok": true, "moved": 2, "new_versions": 0, "skipped": 0, "failed": 0}
{"protocol_version": 1, "ok": true, "ingest_running": false, "outgest_running": false,
 "photo_count": 4213, "last_import": "2026-06-20T14:02:00Z", "backup_drive_mounted": true,
 "backup_configured": true, "daemon_version": "0.4.0", "paused": false,
 "capabilities": {"sd_card_watch": true, "backup": true, "ac_power_gate": true,
                  "lightroom_check": true},
 "activity": {"phase": "verifying", "volume": "Untitled", "done": 120, "total": 412,
              "current_file": "DSC00120.ARW", "started_at": "2026-11-07T18:03:11Z"},
 "backup": {"path": "/Volumes/MyBackupDrive", "pending": false, "last_outcome": "ok", "last_error": "",
            "last_run_at": "2026-11-07T18:01:40Z", "last_success_at": "2026-11-07T18:01:40Z",
            "files_copied": 412, "files_failed": 0, "files_kept": 0, "catalog_error": ""},
 "last_card": {"id": 12, "volume_name": "Untitled", "volume_uuid": "0E1D2C3B-…",
               "started_at": "2026-11-07T17:58:02Z", "finished_at": "2026-11-07T18:09:30Z",
               "safe_to_format": true, "files_total": 412, "bytes_total": 23400000000,
               "files_verified": 412, "files_problem": 0, "files_new": 400, "files_existing": 12,
               "files_reused": 0,
               "file_types": "ARW 206 · JPG 206", "camera_models": "ILCE-7CM2",
               "capture_first": "2026:11:07 09:12:44", "capture_last": "2026:11:07 16:40:02",
               "backup_state": "verified", "problems": [],
               "report_path": "/Users/me/Photos/reports/20261107_175802_Untitled.txt"}}
{"protocol_version": 1, "ok": true, "card": { …same shape as last_card… }}
{"protocol_version": 1, "ok": true, "outcome": "failed", "files_copied": 10,
 "files_failed": 2, "files_kept": 0, "backup_error": "Backup drive is full", "catalog_error": ""}
{"protocol_version": 1, "ok": true, "photos": 799, "bytes": 25300000000, "file_types": "CR3 799",
 "on_backup": 799, "removed": 799, "failed": 0}
{"protocol_version": 1, "ok": true}
{"protocol_version": 1, "ok": true, "paused": true}
{"protocol_version": 1, "ok": false, "error": "ingest_already_running"}
{"protocol_version": 1, "ok": false, "error": "outgest_already_running"}
{"protocol_version": 1, "ok": false, "error": "ingest_paused"}
{"protocol_version": 1, "ok": false, "error": "outgest_paused"}
{"protocol_version": 1, "ok": false, "error": "no_card"}
{"protocol_version": 1, "ok": false, "error": "no_report"}
{"protocol_version": 1, "ok": false, "error": "card_busy"}
{"protocol_version": 1, "ok": false, "error": "verify_unavailable"}
{"protocol_version": 1, "ok": false, "error": "backup_not_configured"}
{"protocol_version": 1, "ok": false, "error": "invalid_file_type"}
{"protocol_version": 1, "ok": false, "error": "unknown_command"}
{"protocol_version": 1, "ok": false, "error": "bad_request"}
{"protocol_version": 1, "ok": false, "error": "internal_error"}
```

`outgest_now` never replaces a filed export. If a file with that name but different content
is already in the month folder (a re-export), the new one is filed next to it as
`name-2.jpg`, then `-3` and so on; `new_versions` is how many of `moved` were. `skipped` counts
exports left in `processed/` because an identical file is already filed.

**Concurrency:** the core holds its own mutex around `RunIngest`/`RunOutgest` and returns
`ingest_already_running` / `outgest_already_running` rather than queuing. The frontend
displays the error; it does not retry automatically. The `paused` check happens before
the mutex is even attempted, so `ingest_paused`/`outgest_paused` and
`ingest_already_running`/`outgest_already_running` are mutually exclusive outcomes.

**Degraded-capability surfacing:** `capabilities` reports which optional binaries the
daemon found at startup (`sd_card_watch`=diskutil, `backup`=rclone, `ac_power_gate`=pmset,
`lightroom_check`=pgrep). A `false` value means that feature is disabled for this daemon
run; the frontend shows it in the panel's settings instead of requiring a log tail. Static per daemon
process. `backup_configured` distinguishes "no backup path set" from "backup drive
unplugged" — both report `backup_drive_mounted: false` but call for different guidance.

**Report fields in `status`** (all additive; a client must tolerate their absence,
which is what an older daemon sends):
- `file_types` — always present: every known camera type in display order, then custom
  types. Each `{"ext": ".arw", "label": "Sony RAW", "enabled": true, "custom": false}`.
- `card_preview` — present while a card that has been scanned is still mounted (§11):
  `{"volume_name", "checked_at", "files_total", "bytes_total", "files_new", "bytes_new",
  "files_in_library", "files_ignored", "files_unhandled", "new_file_types"}`. The frontend
  shows it until a `last_card` with a later `finished_at` arrives.
- `activity` — live progress. `phase` is one of `idle` · `scanning` (quick preview) · `copying` (card → inbox) ·
  `importing` (inbox → originals) · `backing_up` · `verifying`. `total: 0` means
  unknown (a backup knows its total only when it has nothing but this run's imports to
  copy, not when it is catching up on a missed one). `volume` is set for card phases.
- `backup` — `path` (the configured backup root, `""` when none; absent from older
  daemons), the most recent `backup_runs` row, and `pending` (see "Automatic backup
  retry" above; always `false` when no backup is configured, and `false` on an empty
  library). `last_error` is a plain sentence ("Backup drive is full"), not rclone output.
  `files_kept` (absent from older daemons = 0) counts library files that changed after
  they were backed up — typically an editor saving metadata into a JPG. The backup is
  `--immutable`, so it kept the earlier (camera) version; with `last_outcome: "ok"` this is
  a warning, not a failure, and does not make the backup pending. The panel's settings show
  "N library files were changed by another app — the backup kept the originals";
  `framelog.log` lists them (`changed in library: <path>`).
  `catalog_error` (absent from older daemons = "") is a plain sentence saying why the most
  recent catalog snapshot (§13) tried on the current `path` failed, `""` if it was saved.
  Attempts that never got to a snapshot, such as `drive_missing`, don't clear it. A warning
  only: it changes neither `last_outcome` nor `pending`. `backup_now` returns it too.
- `library_check` — the library check's state and counts (§15).
- `last_card` — the newest `card_reports` row. Absent until the first card has been
  verified. `problems` is always an array. `files_reused` (absent from older daemons = 0)
  is how many verified files were confirmed by size and fingerprint instead of re-read;
  the receipt and notification say so instead of claiming "byte-for-byte" for those. Clicking
  the card notification opens `report_path`.

`verify_card` errors: `no_card` (no removable volume with `DCIM/` or
`PRIVATE/M4ROOT/CLIP/`), `card_busy` (a card is being copied/verified right now),
`verify_unavailable` (SD card watcher disabled — diskutil or rclone missing).

**`status` is served by a separate handler** that never shares a lock with
`ingest_now`/`outgest_now`. A slow ingest must not make the core look unreachable to a
polling status client.

**Error strings match wire JSON exactly.** `ErrIngestAlreadyRunning.Error()` returns
`"ingest_already_running"` — used verbatim as the JSON `"error"` field value.

## 4. Core reachability and status display (FL-604)

The Swift app determines display state by combining a **socket ping** (POSIX `connect()`
to the socket path — returns in microseconds) with the **DB snapshot**:

| Socket | DB | Display |
|--------|-----|---------|
| down | missing | "Set up Framelog", with Install core |
| down | exists | "Framelog’s core stopped", with Restart core |
| up | empty | "Ready for a card", "No photos imported yet" |
| up | has photos | "Ready for a card", "N photos, last import X ago" |

With the core up, more pressing states replace "Ready for a card", in this order: a run in
progress, paused, a new card's preview, the last card's verdict (while the card is still
inserted; otherwise 10 minutes if safe, 24 hours if not), a failed or overdue backup, a
failed catalog snapshot (only while the backup drive is connected).

"Core stopped" is the key distinction: when `framelogd` crashes, launchd restarts it
automatically (`KeepAlive=true`). During that window `catalog.db` still exists from the
last run. Without the socket ping, the menu bar would silently show stale data as if
everything were fine.

While the socket is down the frontend reads `crash.log` (§8) and shows its reason: the
first `panic:` or `fatal error:` line, or else the last line. Lines in the §7 log format,
and anything before them, are ignored; versions up to 0.22.0 also wrote those there. The
core moves a crash out of `crash.log` as soon as its socket answers, so the reason stays
visible through a crash loop but is never shown for a later, unrelated stop.

## 5. Notification / freshness model

No push channel. The frontend polls `status` on a 15-second timer and diffs
`last_import` / `photo_count` against the previous poll. If `last_import` advanced, a
local `UserNotification` fires. Only answers from the core count, and the first one
seeds the comparison. This handles SD-card-triggered ingests (which happen
entirely inside the core with no frontend request).

The same poll drives two more notifications, each fired only on a transition (the
values present on the app's first poll seed the comparison and never notify):
- `last_card.id` changed → "Untitled is safe to format" / "Don't format Untitled yet"
  with the first problem.
- `backup.last_run_at` changed and `backup.last_outcome == "failed"` → "Backup failed"
  with `last_error`.
- `backup.catalog_error` went from empty to not empty → "Catalog not backed up".

**Do not change the 15-second idle poll interval** without also updating this document and
verifying the UNUserNotificationCenter throttling does not suppress rapid successive
notifications. While `activity.phase != "idle"` the frontend polls every **2 seconds**
so progress in the open panel and the menu bar icon's ring moves. Because each phase
goes idle before the next one starts, the frontend treats a run as finished only after
the core has reported idle for ~4 s (two fast polls), and keeps the 2 s cadence until
then; after that it drops back to 15 s (immediately if the core stops answering).
Notifications are transition-only, so the fast cadence cannot multiply them.

The frontend also polls every 2 seconds while its panel is open, and once immediately
when macOS reports a volume mounted or unmounted, so an unplugged drive or a new card
shows right away.

## 6. XMP / git behaviour

**Everything in this section is opt-in and off by default.** It is controlled by
`"xmp_sync"` in `framelog_config.json`, set with `framelogd xmp-sync on|off` (no
argument prints the current value) and read once at daemon startup — a change needs a
daemon restart. There is no IPC command for it.

With XMP sync **off** (the default): ingest writes no `.xmp` sidecars, nothing runs
`git`, the XMP watcher is not started, startup does not `git init originals/`, and
`git` need not be installed. An existing `originals/.git` is left untouched.
`framelogd install --remote <url>` ignores the remote with a warning and installs anyway
(the menu bar app passes its saved remote on every install, including the automatic
one after an upgrade).

`framelogd clean-xmp [--dry-run]` deletes every `.xmp` file (any case, regular files
only, symlinks not followed) under `originals/`, skipping `.git/` so the sidecars stay
recoverable from history. It deletes Lightroom/Camera Raw sidecars too, not just the
ones ingest wrote. It is refused while XMP sync is on (the watcher would commit the
deletions). The backup drive keeps its copies — backup never deletes.

With XMP sync **on**, the rest of this section applies.

**Non-DNG files** (RAF, CR3, ARW, HEIC, HIF, JPG): Lightroom writes a `.xmp` sidecar next to
the file. The XMP watcher detects the write via fsnotify, waits 10 seconds (debounce to
collapse burst edits), then runs `git add -A && git commit` in `originals/`.

**DNG files**: DNG embeds XMP internally. Lightroom writes edits back into the DNG file
itself (not a sidecar). Ingest does **not** create a `.xmp` sidecar for DNG files —
doing so causes Lightroom to read the sidecar instead of the embedded data, hiding develop
edits. The XMP watcher detects a WRITE event on the `.dng` file, then runs
`exiftool -xmp -b <file>` to extract the embedded XMP packet and writes it to a `.xmp`
sidecar. The sidecar is then committed by git. This keeps the git history small (XMP
bytes only, not the full DNG binary).

**Formats that embed XMP** are defined in `config.EmbeddedXMPExtensions`. Adding a new
format here automatically applies the extraction behaviour in both ingest and xmpwatcher.

**`originals/` git tracking:**

```gitignore
# managed by framelogd — only XMP sidecars are tracked
*
!*/
!*.xmp
!.gitignore
```

`!*/` is required to un-ignore subdirectories. Without it, `*` ignores `2025/` and
`!*.xmp` never applies to files inside it.

**Push gate:** after committing, the watcher pushes only if both:
- `pmset` reports AC power, **and**
- `pgrep -i lightroom` finds no match (Lightroom is closed)

If either binary is absent, that gate is skipped.

## 7. Log line format

```
2026-06-22 14:03:11 [INGEST] Done: 3 imported, 1 skipped, 0 failed
```

`TIMESTAMP [PREFIX] message` — one logger, always flushed (`fsync` on every write).

Closed set of prefixes — add to this list in the same commit that introduces a new one:

`CORE` · `INGEST` · `OUTGEST` · `XMP` · `GIT` · `BACKUP` · `UPLOAD`

Card verification logs under `CORE` (the SD card watcher's prefix):
`card Untitled: SAFE TO FORMAT — 412/412 files verified (23.4 GB), backup verified`,
followed by one `  problem: …` line per problem and `card report: <path>`.
Backup failures log `[BACKUP] FAILED: <explanation> (N copied, M failed)` followed by up
to 10 `  not backed up: <path>` lines.
Catalog snapshots (§13) log one of `[BACKUP] catalog snapshot saved: <path> (N old removed)`,
`[BACKUP] catalog unchanged since last snapshot: <path>` or
`[BACKUP] WARN catalog snapshot failed (photo backup and earlier snapshots are not affected): <error>`.

Lines go to `framelog.log` and are echoed to stdout, except when stdout is `crash.log`
(under launchd), so they never mix with crash output.

Frontend tails this file for the log viewer. No bare `print()` anywhere in the core.

## 8. File layout on disk

```
~/Photos/
├── inbox/                    ← SD card landing zone, cleared after import
│   ├── duplicates/           ← sources whose hash is already in the catalog;
│   │                           parked by ingest, never re-scanned, user-reviewable
│   └── failed/               ← sources that failed import 3 times (zero-byte,
│                               exiftool errors); quarantined, never re-scanned
├── originals/YYYY/MM/DD/     ← imported files (+ .xmp sidecars, git-tracked, with XMP sync on — §6)
│   └── .git/                 ← XMP sync only: tracks .xmp sidecars (see §6)
├── processed/YYYY/MM/        ← Lightroom exports, organised by outgest
│   ├── web/YYYY/MM/          ← web exports; the only ones uploaded (§16)
│   ├── full/YYYY/MM/         ← full-size exports
│   ├── print/YYYY/MM/        ← print exports (TIFF is filed here too)
│   └── edits/                ← Photoshop files; nothing touches it
├── reports/                  ← one plain-text receipt per verified card (§10)
│   └── YYYYMMDD_HHMMSS_<volume>.txt
├── catalog.db                ← SQLite WAL; core writes, frontend reads immutable
└── framelog.log              ← structured log

<backup path>/                ← the drive chosen in Settings
├── originals/YYYY/MM/DD/     ← copy of the library (rclone, never overwritten)
└── catalog/                  ← dated catalog snapshots (§13)
    └── catalog-YYYYMMDDTHHMMSSZ.db

~/Library/LaunchAgents/
└── com.framelog.core.plist   ← installed by `framelogd install` (FL-303)

~/Library/Application Support/Framelog/
└── framelog.sock             ← v2 IPC socket (FL-302)

~/Library/Logs/Framelog/
├── crash.log                 ← launchd stdout/stderr: the last crash; empty in normal operation
└── crash.previous.log        ← earlier crashes, newest last, each under a "===" line with its time
```

`crash.log` holds only what bypasses the logger: panics, runtime fatal errors, and the
error the core exits with. The core moves that to `crash.previous.log` when it next starts
successfully, or just before it exits with a newer reason. `crash.previous.log` is kept to
about 1 MB by dropping the oldest crashes; the newest is always kept whole. Ordinary log
lines found in `crash.log` (written by versions up to 0.22.0) are dropped, since
`framelog.log` has them.

## 9. Resolved design decisions

- **`crs:` XMP namespace** — out of scope. Nothing in this pipeline writes develop-settings
  XMP; Lightroom owns those tags via its own writes. Not registered in `core/xmp`.
- **`gitops` uses the `git` CLI**, not `go-git`. Matches tested Python behaviour; the
  injectable-path pattern makes it testable without a real git on PATH in CI.
- **Backup uses `rclone copy --immutable`**, not `rclone sync`. A bad delete on the source
  must never propagate to the backup, and neither must a rewrite: once a file is on the
  backup it is never overwritten. If an app rewrites a library file, rclone refuses that
  file (non-zero exit, "immutable file modified"); the backup still counts as `ok` when
  those are the only errors, with the files counted in `backup_runs.files_kept`. A file
  whose bytes still match the backup but whose modification time moved (touched,
  restored) is reported by rclone as "Timestamp mismatch between immutable objects"; it
  is neither kept nor failed, since the backup already holds the same content. Such files
  are counted in the log only.
- **Backup passes `--modify-window 1s`.** exFAT stores times in 10 ms steps, so nearly
  every file on an exFAT backup differed from the library by a few milliseconds. rclone
  then hashed both copies in full, and `--immutable` kept it from correcting the time, so
  every backup re-read the whole library. Dates within 1 s now count as equal; a rewrite
  moves the date further than that and is still detected.
- **Files appear under their real name only when complete.** Ingest writes each library file
  as `.framelog-partial-<name>.tmp` in the destination folder, syncs it, renames it, and
  syncs the folder before the inbox source is deleted. After a crash, the first ingest or
  backup of the new process deletes leftovers in `originals/`, but only regular files whose
  whole name has that exact shape (`config.IsPartialName`). Backups exclude the pattern.
- **Every rclone copy passes `--inplace=false`**, so rclone writes `<name>.<hash>.partial`
  and renames it, whatever `RCLONE_INPLACE` says. With `--immutable`, a truncated file under
  its real name on the backup could never be corrected. rclone before 1.63 can't do this
  and rejects the flag; the error shown is "rclone is too old — run: brew upgrade rclone".
  A leftover `.partial` is reused and renamed when that file is next copied.
- **A cut-off file in `inbox/` is replaced from the card.** Before copying, a file in
  `inbox/` that is shorter than the card's file of the same path, and matches it byte for
  byte as far as it goes, is removed and copied again. Any other file of that name is a
  different photo: it is kept and imported, and the card is not safe to format until its
  own file has been imported too.
- **`outgestwatcher` watches `processed/` and its `web/`, `full/` and `print/`
  folders**, never anything deeper. `YYYY/MM/` folders created by a prior outgest run must not trigger a
  re-scan of already-organised files.
- **Outgest filters on `config.IsOutgestExtension`, not `config.IsImportable`.**
  The import list and the export list are deliberately different: ingest decides what
  enters `originals/` and gets git-tracked, outgest decides what counts as a finished
  export. A PNG export must be filed into `processed/YYYY/MM/` but must never be
  ingested. The export-only list stays narrow because outgest sets
  `status="published"`: Photoshop working files and archival intermediates share the
  export's hash8 prefix and would republish the same catalog row.
  The export set is every known camera type, every type currently imported, and the
  export-only types (`outgestOnlyExtensions`), so it can never miss an import format and
  switching JPEG import off never stops JPEG exports being filed.
- **XMP watcher skips `.git/`** during initial walk. Watching git internals would leak
  fsnotify watches on every commit the watcher itself makes.
- **Socket path is capped at 104 bytes** (macOS `sockaddr_un` limit). Tests use
  `os.MkdirTemp("", "prefix*")` under `/tmp` (short paths), not `t.TempDir()` (long
  paths under the test cache). Violations surface as `bind: invalid argument`.

## 10. End-to-end card verification ("safe to format")

After every automatic card run (copy → ingest → backup) the SD card watcher re-reads
the card and proves every file made it, then records a verdict. `verify_card` runs the
same check on demand, always in full (see "Full vs. incremental" below). Implemented in
`core/cardverify`.

**What is checked.** Every non-hidden file under `DCIM/` and `PRIVATE/M4ROOT/CLIP/` is
inventoried (hidden `._*` / `.DS_Store` / `.Trashes` are Mac-created and skipped; other
card directories — Sony thumbnails, proxies, databases — are regenerated by the camera
and not inventoried). Each file is classified:
- **media** — extension currently imported (`config.IsImportable`); must be verified.
- **sidecar** — `.xml` inside the clip directory (Sony NonRealTimeMeta); copied with its
  clip, counted, not separately verified.
- **ignored** — a known camera type (§12) the user switched off. Listed with state
  `ignored` and noted on the report; does not block (the user chose to drop it).
- **unhandled** — anything else in a media directory. Formatting would destroy it, so
  it blocks the verdict.

For each media file: SHA-256 the bytes **on the card**; look the hash up in `photos`;
re-hash the library file it points at; when a backup is configured and mounted, re-hash
`<backup>/originals/<same relative path>`. Size is compared first, so truncation is
caught without a full read. Because `photos` is keyed by content hash, a file counts no
matter which import put it there (this session, an earlier insert, another card).

**Full vs. incremental.** `verify_card` (the panel's "Check inserted card") is always
a **full** check: every card file and every library/backup copy is read and hashed. The
automatic check after a card run is **incremental**: a media file is not re-read when
the most recent `card_report_files` row for the same `volume_uuid` and `card_path` is
`verified`, its `size` is unchanged, that row's hash still has a `photos` row, and the
card file's quick fingerprint (§11) equals that row's `quick_hash`. Its library and
backup copies are then checked by size only, provided they are at the same path the
earlier row proved (`library_path` / `backup_path`) and were not written to since that
check began: both the copy's modification time and its status-change time (ctime) must
be before the earlier check's `card_reports.started_at`. ctime catches edits by apps that
restore the old modification time or save by swapping in a new file; a copy written in
the same second the earlier check began is re-hashed once. A copy failing any of this
(moved, edited, backup unplugged or not set up last time) is hashed in full. Anything
else — a new file, a changed size or fingerprint, a path whose last check failed, an
empty volume UUID, a `photos` row without `quick_hash` — gets the full check. Trade-off:
corruption that changes neither size nor timestamps (bit rot, a failing disk) is only
caught by the next full check; so is a same-size edit on a backup volume whose
filesystem reports no real ctime (exFAT). The receipt notes how many files were confirmed this way, and
`framelog.log` logs how much data was read (`read X of Y — N files unchanged …` or
`full check: read X`).

**File states** (`card_report_files.state`): `verified` · `not_in_library` ·
`library_missing` · `library_mismatch` · `backup_missing` · `backup_mismatch` ·
`card_unreadable` · `unhandled` · `ignored`.

**Backup states** (`card_reports.backup_state`): `verified` · `not_configured` (library
is the only copy — reported as a note, does not block) · `drive_missing` (blocks: the
user configured two copies, only one is provable) · `incomplete` (blocks).

**Verdict.** `safe_to_format` is true iff every media file is `verified`, there are no
`unhandled` files, and `backup_state` is `verified` or `not_configured`. A card with no
media is safe. A card with neither `DCIM/` nor the clip directory at check time was pulled
out, not empty: it is never safe, and the problem says to insert it again. Copy errors
from the card run are listed in `problems` as context but do not decide the verdict — the
per-file check does.

**Receipt.** `~/Photos/reports/YYYYMMDD_HHMMSS_<volume>.txt` (local time; never
overwritten — a same-second re-check gets `-2`): verdict, card identity, counts, types,
camera, capture range, new vs. already-imported, library/backup tallies, problems, then
every file with its state, problem files first.

**Identity.** Card volume names are not unique (every Sony card is "Untitled"), so
reports carry diskutil's Volume UUID, which also changes when the card is reformatted.

## 11. Instant card preview

Before copying anything, the SD card watcher fingerprints each media file on the card
with a **quick hash** — SHA-256 over the file size, its first 64 KiB, and its last 64 KiB
(`hasher.QuickHash`; the whole file if under 128 KiB) — and looks it up in
`photos.quick_hash`. At most 128 KiB is read per file, so a full card is previewed in
seconds. The result ("312 new · 1,040 already imported") is logged, exposed as
`card_preview` in `status`, and decides what is copied:

- Only the files the preview calls new are copied, via
  `rclone copy <DCIM|CLIP> inbox/ --files-from-raw <list> --ignore-existing`, plus the
  `C####M01.XML` sidecar of every new clip. Re-inserting an imported card copies nothing.
- A quick hash is a hint, never proof. §10 verification still uses full SHA-256 and alone
  decides `safe_to_format`. If verification finds a file `not_in_library` that the preview
  had skipped (a wrong quick match), the run copies those files, imports, and verifies
  again — once — before saving the report.
- Ingest stores the quick hash of every file it imports. Rows imported earlier are filled in
  by a background backfill at daemon start (`cardverify.BackfillQuickHashes`); until then
  those photos look new to the preview and are copied again, then parked by ingest as
  duplicates — slower, never unsafe.
- Without a catalog (verification disabled) or if the preview fails, the watcher falls back
  to copying every importable file.

## 12. File types

`config.KnownMediaTypes` lists every camera format Framelog recognises (Sony ARW and HIF,
Canon CR3/CR2, Nikon NEF, Fujifilm RAF, OM System ORF, Panasonic RW2, DNG, HEIC, JPEG,
MP4, MOV, WAV). **All are imported by default.** The user can switch any off and add
custom extensions (`set_import_types`, persisted as `import_types` in
`framelog_config.json`). On a card:

| Type | Copied & imported | On the report | Blocks "safe to format"? |
|---|---|---|---|
| switched on (known or custom) | yes | verified / problem | if not verified |
| known, switched off | no | `ignored`, plus a note | no |
| anything else in `DCIM/` or the clip folder | no | `unhandled` | yes |

Every known type defaults to on so nothing becomes `ignored` without the user choosing it.
`.xml`, `.xmp` and `.png` can never be imported. Turning a type off does not affect
outgest: exports of every known type are still filed.

## 13. Catalog snapshots on the backup drive

After every photo backup in which rclone ran against a mounted drive (outcome `ok` or
`failed`; after an import or from `backup_now`), the core saves a snapshot of `catalog.db`
as `<backup>/catalog/catalog-YYYYMMDDTHHMMSSZ.db` (UTC; no colons, for exFAT).

- **Consistent:** made with `VACUUM INTO` over its own read-only connection, so it includes
  rows still in the write-ahead log and never blocks `status`. It is a single self-contained
  file with no `-wal` or `-shm`.
- **Never half-written:** made on the local disk, passed through `PRAGMA integrity_check`,
  copied to `catalog-incomplete.partial` on the drive, flushed, read back and compared by
  SHA-256, and only then renamed. An interrupted run leaves at most the `.partial` file,
  which the next run replaces.
- **Skipped when unchanged:** if the newest snapshot is intact and has the same content
  (ignoring `backup_runs`, which gains a row on every backup), no new one is saved.
- **The newest 10 are kept** (`backup.MaxCatalogSnapshots`). Older ones are deleted only
  after the new one is in place, and only regular files with exactly the name above. An old
  snapshot is kept beyond the limit if it lists **more** photos than the new one, or cannot
  be read: a smaller catalog may mean it was emptied or damaged, and no number of later
  backups may push out the good copy. After photos are removed on purpose (§14) this keeps
  up to 10 older snapshots for longer than usual, which is harmless.
- **Never affects photos:** a failed snapshot is logged (§7) and shown as a warning
  (`backup.catalog_error`, §3). It does not change the backup's outcome or `pending`, and
  card verification does not look at it. The next backup tries again.

The card check runs after the backup, so an import's own card report is in the *next*
snapshot, not the one saved by that import.

## 14. Removing photos

`remove_photos` takes photos out of the library: their files and sidecars go to the Trash
and their `photos` rows are deleted. Nothing is ever deleted outright. It is the only
operation that removes library photos. Besides it, only `repair_photos` (§15) touches the
backup's.

**Request.** `paths` are absolute files or folders inside `originals/`; folders are searched.
`dry_run: true` only counts. A real run must repeat the dry run's `photos` as `expected`; any
other number changes nothing and answers `selection_changed`, so the user never removes more
than they were shown. `from_backup: true` also moves the copies in `<backup>/originals/`
to that drive's own Trash.

**What is selected.** Regular files of any type outgest files (§12: known, imported, or PNG),
whether or not the catalog lists them. Hidden files, links and other types are left alone. An
`.xmp` / `.xml` sidecar goes with its photo unless another photo of the same name stays.

**Reply**, when finished: `photos`, `bytes` and `file_types` describe the selection,
`on_backup` how many have a copy on the connected drive (0 when it isn't connected).
`removed` / `failed` are 0 in a dry run; `failed` photos are still in the library, and the
log names them.

**Order.** In batches of 50: backup copy, then catalog row, then library file. Interrupted
anywhere, the photo is still in the library, so it can be selected again. A photo whose
backup copy can't go to the Trash is not removed from the library either. A photo whose
library file can't gets its row back. If the backup drive disappears, the run stops.

**Afterwards.** The core doesn't remember removed photos: a card that still holds one
imports it again. To undo a removal, move the files from the Trash to `inbox/`.

Errors: `ingest_already_running` (an import, backup, or card copy or check is in progress),
`outside_library`, `whole_library` (`originals/` itself), `selection_changed`,
`backup_not_connected`, `trash_unavailable` (macOS's `trash` command, macOS 15 and later,
was not found), `internal_error`. Works while paused. Older daemons answer
`unknown_command`.

## 15. Library check

A file can go bad on a disk without anything noticing. The core re-reads every copy of every
photo, in `originals/` and on the connected backup drive, and compares it with the SHA-256
recorded at import. Each result is one `copy_checks` row, so a check interrupted by anything
carries on with the copies still due.

**When.** A copy is due when it was never checked, was last checked over 30 days ago, was
`damaged` or `missing` over a day ago, or was asked for with `check_library`. Due copies are
read in the background, on AC power. The backup drive is only read once it has been connected
for 30 minutes: macOS won't eject a drive with an open file on it, and a drive plugged in for
one card is soon ejected. `check_library` skips both conditions. The check gives way to any
import, backup or card run, even inside a file, and stops while paused.

**States.** `ok`. `damaged`: an unreadable file, or wrong contents although nothing has saved to
the file since its last check (since the import, if it was never checked). `changed`: wrong
contents, but saved to since; an editor did that, and it is not a problem. Saved to means a
later modification time or, in the library, a later change time (ctime), because some apps
keep the old modification time. `missing`: not there. A drive or folder
that can't be read at all gives no results, only `error`.

**`status`** has `library_check`: `running`, `place` (`library` / `backup`, being read now),
`done`, `total`, `library_checked_at` / `backup_checked_at` (when the copy checked longest ago
was checked, `""` until all have been), `damaged`, `repairable`, `changed`, `library_missing`,
`backup_missing` (not counting photos also gone from the library), and `error` (a plain
sentence, `""` when fine).

**`check_library`** makes every copy due and replies at once; follow it in `status`. Error:
`ingest_paused`. With `"stop": true` it ends the running check instead, and none starts
unasked for 24 hours (in memory only). The frontend also sends that when macOS is about to
unmount the drive being read.

**`library_report`** lists what didn't match, damaged first, at most 500: `{"ok": true,
"problems": [{"path": "/Users/me/Photos/originals/…", "place": "backup", "state": "damaged",
"repairable": true}]}`. `path` is always the library path.

**`repair_photos`** replaces every `repairable` copy with the photo's other copy: a damaged
copy whose other copy was good, or not checked yet. `expected` must equal `repairable`; any
other number changes nothing. The good copy is written next to the damaged file, read back and
compared with the import hash before anything moves. Then the damaged file goes to the Trash as
`<name> (damaged).<ext>`; if it can't, it is put back. Reply: `{"ok": true, "repaired": 2,
"failed": 0}`. Errors: `ingest_already_running`, `selection_changed`, `backup_not_connected`,
`trash_unavailable`, `internal_error`. Works while paused.

Older daemons send no `library_check` and answer `unknown_command`.

## 16. Uploading to Photo Maps

The site owns the wire protocol (`docs/UPLOAD_PROTOCOL.md` in
[thevedantmodi/photo-maps](https://github.com/thevedantmodi/photo-maps), version 1). The
core is a client of it. `core/upload/testdata/contract/` is a copy of the site's
`contract/upload/`; refresh it with `scripts/sync-contract.sh`, and CI fails when it drifts.

**Only on request.** Exporting or filing a photo never uploads it.

**Settings.** `set_upload_config` saves `url` (`https`, or `http` for localhost) as
`upload_url` in `framelog_config.json`, and `token` in the login Keychain (service and account
`framelog-upload`, written through `security -i` so it is never an argument). A blank `token`
keeps the saved one. Error: `invalid_upload_config`. `status` carries
`"upload": {"url": "…", "configured": true}`; the token is never returned or logged.

**Dry run** (`dry_run: true`, `paths` = files or folders). Every path, links followed, must be
inside `processed/web/`, else `outside_web_folder`. Only names are sent to the site. Reply:

```json
{"protocol_version": 1, "ok": true, "files": [
  {"path": "…/b_0badf00d-2.jpg", "friendly_name": "b-0badf00d-2", "suggested_name": "b-0badf00d-2",
   "result": "same_shot", "detail": "", "has_location": false, "has_date": true,
   "matches": [{"friendly_name": "kyoto", "status": "published", "caption": null, "thumb_url": "…"}]}]}
```

`result` is `new`, `same_shot`, `name_taken`, `already_uploaded` (the site still has it and
`uploads` has this content) or `unsupported` (`detail` says why: not JPEG/PNG/HEIC, over
250 MB, unreadable).

**Upload** (`files`, each with `action` `new` | `replace` | `upload_as_new` | `skip`). For
`replace`, `friendly_name` is the posted photo's. The link name is the export's slugified `XMP-dc:Title`, else its
filename. Everything is sent with `publish: false`; the site publishes a new photo anyway when
the file has a title, caption, alt text, location and date, else keeps it a draft. A replaced
photo keeps its status, caption, alt text and location. An export lacking a date or camera
gets them from the catalog (by `hash8`) on a temporary copy; the export is never modified.
Reply: `{"ok": true, "results": [{"path", "friendly_name", "outcome": "uploaded" | "skipped"
| "failed", "status", "detail"}], "error": ""}`. A file the site refuses is `skipped` or
`failed` and the rest go on; `error` is set when the run stopped early.

Errors: `upload_not_configured`, `upload_unauthorized`, `upload_unreachable`,
`upload_already_running`, `outside_web_folder`, `internal_error`. Uploads run while paused,
since they only ever happen on request. A dry run or upload replies when it has finished, as
`ingest_now` does.
