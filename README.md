# Framelog

Framelog is a digital asset management (DAM) tool that 
watches for an SD card, imports your photos, tracks edit history in git,
and organizes exports — all automatically.

---

## Install

### Option A: Homebrew (recommended)

```bash
brew tap thevedantmodi/framelog
brew install --cask framelog
xattr -dr com.apple.quarantine /Applications/Framelog.app   # app is unsigned; lets macOS open it
```

Open **Framelog** from Launchpad or Spotlight. Click the menu bar icon (a
small lens) → **Install Core…**. The daemon (background agent) is now running and
will start automatically every time you log in.

### Option B: Download the DMG

1. Go to the [Releases](https://github.com/thevedantmodi/framelog/releases)
   page and download the latest `Framelog-<version>.dmg`.
2. Open the DMG and drag `Framelog.app` to `Applications`.
3. Open `Framelog.app` from `Applications`. It appears in the menu bar.
4. Click the menu bar icon → **Install core**.

> **First-launch warning:** Framelog isn't signed with an Apple Developer
> ID (that costs $99/year, and this is a personal project). macOS will warn
> you the first time you open it. Right-click the app → **Open** → **Open**
> in the dialog that follows. You only need to do this once.

---

## Using it

Once installed, Framelog runs itself:

1. **Insert an SD card.** Within seconds Framelog tells you what's on it —
   "Untitled inserted: 312 new files to import, 1,040 already in your
   library" — and copies only the new files into a staging folder. Then it
   imports them:
   files are hashed (to catch duplicates), renamed, and sorted into
   `~/Photos/originals/YYYY/MM/DD/`.
    - Each file is named as `YYYYMMDD_HHMMSS_[8letterhash]`.
    - Sony XAVC video is also picked up from `PRIVATE/M4ROOT/CLIP/`, where
      those cameras write clips instead of `DCIM/`. Each clip's
      `C####M01.XML` sidecar comes along: it supplies the local capture time
      (the MP4 itself only stores UTC) and the camera body, and is kept
      untracked next to the imported clip for its lens and LUT details.
2. **Edit in Lightroom.** Point Lightroom at `~/Photos/originals/` as your
   catalog folder. Edit as normal.
3. **Your edits are saved to history automatically.** A few seconds after
   you save an edit in Lightroom, Framelog commits it to a local git history
   inside `originals/`. If you ever need to undo an edit or see what changed,
   that history is there.
4. **Export from Lightroom into `~/Photos/processed/`.** Framelog notices
   the export and files it into `processed/YYYY/MM/`.
5. **(Optional) Back up automatically.** If you've set a backup drive (see
   below), every import is copied there too. If a backup fails (drive full,
   unplugged, read-only), the panel says why, you get a notification, and
   the next import retries it — or click **Retry Backup**. Framelog's
   catalog (the list of everything imported, and your card history) is saved
   to the drive as well; see [Restoring the catalog](#restoring-the-catalog-from-your-backup-drive).
6. **Know when the card is safe to format.** After every card import,
   Framelog re-reads every photo and video on the card and checks it
   byte-for-byte (SHA-256) against your library *and* your backup drive.
   You get a notification — **"Untitled is safe to format"** or
   **"Don't format Untitled yet"** with the reason — and a plain-text
   receipt in `~/Photos/reports/` listing every file and where it went.
   No counting photos, no keeping logs.

### Is it safe to format my card?

Click the menu bar icon. A green ring and **Untitled is safe to format** means
every photo and video on the card was found, intact, in your library and
(if you set one up) on your backup drive. An amber ring and **Don’t format
Untitled yet** means something isn't proven safe, with the reason under it, e.g.:

- *files are not in the library yet*: an import failed; check
  `~/Photos/inbox/failed/` or click **Import**.
- *not on the backup drive yet*, or *This Mac has the only copy*: plug the
  drive in and click **Retry backup**. If the card is still inserted, Framelog
  checks it again afterwards.
- *a type Framelog doesn't import*: something unexpected is on the card;
  copy it off by hand before formatting.

**Open receipt** shows the proof: how many files are on this Mac and on the
drive, then every file by name. Click a file to see its name in your library,
or **Problems** to see only the ones that need you.

**Check inserted card** (under **Settings → Recent cards**) re-reads whatever card
is inserted without re-importing it, handy right before you format. Always
format in the camera, not on the Mac.

You generally don't need to open the app at all, but here's what's in the panel:

| Where | What it does |
|---|---|
| Dial | A ring that fills while a card is copied, imported, backed up and verified. Green: safe to format. Amber: needs you. Dashed: the background daemon isn't running. The menu bar icon is a small version of it. |
| Rows under the dial | The last card and your backup drive. After a card, how many of its files are on this Mac and on the drive. Click the drive to open your backup in Finder. |
| Import | Move anything waiting in `~/Photos/inbox/` to `originals/`, sorted by date, without waiting for a card. |
| Sort exports | Move finished exports in `processed/` into folders by year and month. |
| Pause / Resume | Stop all automatic imports and exports (e.g. before you unplug a drive). Nothing is lost; pending work runs once you resume. |
| Settings → Recent cards | The last ten card checks, each with its receipt. |
| Settings → Backup drive | Choose an external drive to copy `originals/` and Framelog's catalog to after every import. |
| Settings → File types | Choose which camera file types are imported (all known types are on by default). Add your own extension with **Add type**. A type you switch off is skipped and noted on the receipt; it doesn't stop the card being "safe to format", because you chose it. |
| Settings → Keep panel open | On: the panel floats above other windows until you click the menu bar icon or press Esc, and you can drag it anywhere. Off: it closes when you click elsewhere. |
| Settings → Launch at Login | Whether the app opens automatically at login. |
| Settings → Git remote | Point the `originals/` history at a remote git repo so your edit history is backed up off your Mac too. |
| Settings → Open log | Opens the daemon's log for troubleshooting. |
| Settings → Receipts folder | The plain-text receipts, one per checked card. |
| Settings → Run setup | Re-registers the login item and notification permission, if either got reset. |
| Settings → Restart core | Restarts the daemon; use this if it seems stuck. |
| Settings → Reinstall core | Installs the background daemon again from this app. |
| Settings → Quit | Quits the app only. The background daemon keeps running, so imports still happen. |

The panel follows your Mac's light or dark setting. Warnings about missing
[optional features](#optional-features-and-what-happens-without-them) are at the
top of **Settings**.

### Optional features and what happens without them

Two things (`exiftool`, `git`) are required — the daemon won't start
without them. Everything else degrades gracefully; you'll see a warning
under **Settings** instead of a silent failure:

| Feature | Needs | If missing |
|---|---|---|
| SD card auto-detection + backups | `diskutil`, `rclone` | SD card watching and backups are disabled. You can still drop files into `~/Photos/inbox/` manually and click **Import**. |
| Push-on-AC-power-only | `pmset` | Edit history is pushed to your git remote regardless of power state. |
| "Don't push while Lightroom is open" | `pgrep` | Edit history is pushed even while Lightroom is open. |

If you installed via the Homebrew cask, `exiftool`, `git`, and `rclone` are
pulled in automatically as dependencies — nothing to install by hand.
If you installed the DMG directly, get them via Homebrew:
`brew install exiftool git rclone`.

---

## Where your files live

```
~/Photos/
├── inbox/                  ← SD card staging area, cleared after each import
│   ├── duplicates/         ← files already in your library — parked here, not re-imported
│   └── failed/             ← files that couldn't be imported after 3 tries (corrupt/unreadable)
├── originals/YYYY/MM/DD/   ← your imported photos + edit-history sidecar files
├── processed/YYYY/MM/      ← your Lightroom exports, auto-filed by date
├── reports/                ← one receipt per checked card: verdict + every file and where it went
├── catalog.db              ← Framelog's internal database — don't edit by hand
└── framelog.log            ← plain-text log, useful for troubleshooting
```

`originals/` is a git repository, but it only tracks the small edit-history
files (XMP sidecars), not your actual photos — so it stays small even with a
huge photo library.

---

## Restoring the catalog from your backup drive

The catalog, `~/Photos/catalog.db`, is Framelog's list of every photo it has
imported and every card it has checked. After each backup, Framelog saves a
dated copy in the `catalog` folder on your backup drive, next to `originals`:

```
catalog-20261221T140311Z.db      ← saved 21 December 2026, 14:03:11 UTC
```

It keeps the newest 10, plus any older one that lists more photos than the
newest does. If nothing changed since the last copy, it doesn't save another.

If your Mac died, or the catalog was lost or damaged:

1. **On a new Mac, bring the photos back first.** Use the same macOS account
   name as before, because the catalog remembers where each photo is
   (`/Users/<name>/Photos/originals/…`). Install Framelog, then copy the
   `originals` folder from the backup drive into `~/Photos/`.
2. **Stop Framelog.** Choose **Settings → Quit**, then stop the background
   daemon too; quitting the app doesn't do that. In Terminal:

   ```bash
   /Applications/Framelog.app/Contents/MacOS/framelogd uninstall
   pgrep framelogd
   ```

   This doesn't touch your photos. The second line must print nothing; if it
   prints a number, wait a few seconds and run it again. Don't go on while
   Framelog is running.
3. **Move the old catalog out of the way,** together with `catalog.db-wal` and
   `catalog.db-shm` if they are there. Those two hold unfinished changes for
   the *old* catalog. Left beside a restored one, they can damage it.

   ```bash
   mkdir -p ~/Photos/old-catalog
   mv ~/Photos/catalog.db* ~/Photos/old-catalog/
   ```

   "No matches found" just means there was no old catalog.
4. **Copy the snapshot back** under the name `catalog.db`. Usually you want the
   newest one. If the catalog had been emptied or damaged, pick one from before
   that happened; a sudden drop in file size is a good clue.

   ```bash
   cp "/Volumes/<your drive>/catalog/catalog-20261221T140311Z.db" ~/Photos/catalog.db
   ```
5. **Start Framelog.** Open the app and click **Install core**. Check that the
   number of photos looks right, then delete `~/Photos/old-catalog`.

Photos imported after the snapshot was saved are still in `originals/`, but the
restored catalog doesn't list them. If their card isn't formatted yet, insert it
again: Framelog imports them again under the same file names and lists them.

---

## Trying it without a card (for development)

```bash
cd core && make sim
```

This runs the real pipeline against a generated Sony α7C II card in a
throwaway folder — no SD card, reader, or photos needed — and walks through
eleven situations: a fresh card, re-inserting it, shooting more, the backup
drive unplugged, the backup drive full, a corrupted library file, an
unknown file type, switching JPEG off, the quick check guessing wrong,
another app rewriting a library photo, and the catalog being backed up.
Each one prints what Framelog decided and whether that was right. Add `-v`
(`make sim ARGS=-v`) to watch the log as it's written, `-real-rclone` to use
your installed rclone, and `-keep` to keep the sandbox afterwards.

---

## Troubleshooting

**"Framelog’s core stopped" won't go away.**
Click **Settings → Open log** and look at the last few lines. Also check
`~/Library/Logs/Framelog/crash.log` — if it has anything in it, that's the
crash reason. Once the core is running again, that output moves to
`crash.previous.log` in the same folder. Try **Restart core**; if that doesn't help, **Settings → Reinstall core**
to reinstall the launchd job from scratch.

**Nothing happens when I insert an SD card.**
Check for a warning about SD card detection under **Settings** — you may be
missing `diskutil` or `rclone`. You can still import manually: copy the
photos into `~/Photos/inbox/` and click **Import**.

**A photo didn't import.**
Check `~/Photos/inbox/duplicates/` (it's probably already in your library)
and `~/Photos/inbox/failed/` (it couldn't be read after 3 attempts — the file
may be corrupt).

**Backup drive shows disconnected but it's plugged in.**
Reopen **Set Backup Drive…** and re-select it — the daemon needs the exact
mount path, which can change between plug-ins for some drives.

**I want to check things from the terminal instead.**
```bash
tail -f ~/Photos/framelog.log
echo '{"command":"status"}' | nc -U ~/Library/"Application Support"/Framelog/framelog.sock
```

---

## Uninstalling

Click the menu bar icon and look for the daemon's install location, or run:

```bash
/Applications/Framelog.app/Contents/MacOS/framelogd uninstall
```

then drag `Framelog.app` to the Trash. Your photos in `~/Photos/` are never
touched by uninstalling.

---

## For developers

The sections below are for people building or contributing to Framelog
itself — not needed to just use the app.

### Build from source

```bash
git clone https://github.com/thevedantmodi/framelog
cd framelog
make release          # builds Go + Swift, bundles framelogd into .app, creates DMG
# → open build/Framelog-<version>.dmg
```

```bash
make build        # build Go binary + Swift app
make build-go     # Go only
make build-swift  # Swift only
make test         # Go tests (race detector) + Xcode tests
make sha          # print sha256 of the DMG (for Homebrew cask)
make clean        # remove build artefacts
```

Run the daemon directly (dev/testing):

```bash
cd core
go build -o framelogd ./cmd/framelogd
./framelogd run          # foreground
./framelogd install      # as a launchd agent
./framelogd uninstall
```

Reset a dev/test environment:

```bash
cd core && make reset   # removes ~/Photos/{inbox,originals,processed}, catalog.db, log, triggers
```

### Cutting a release

```bash
echo "0.2.0" > VERSION
git add VERSION && git commit -m "chore: bump version to 0.2.0"
git tag v0.2.0 && git push origin main && git push origin v0.2.0
```

Pushing the tag triggers CI, which builds the DMG and creates a GitHub
Release automatically. See `docs/RELEASE_RUNBOOK.md` for the full process,
including the Homebrew tap update.

### Architecture

```
framelogd (Go daemon)
├── SD card watcher      polls /Volumes every 2s; copies DCIM + PRIVATE/M4ROOT/CLIP → inbox/ via rclone on mount
├── ingest               hash → dedup/quarantine → rename → originals/ → catalog.db → git commit → backup
├── XMP watcher          fsnotify on originals/; debounce → git commit → push (gated on AC power + Lightroom closed)
│   └── DNG handling     exiftool -xmp -b extracts embedded XMP to .xmp sidecar
├── outgest watcher      fsnotify on processed/; debounce → organise into YYYY/MM/
├── backup               rclone copy originals/ → configured backup path, after ingest; then a dated catalog.db snapshot
└── IPC server           Unix socket (v2 IPC): ingest_now / outgest_now / status / pause / resume / set_backup_path

Framelog.app (Swift menu bar)
├── polls catalog.db read-only every 15s (photo count, last import)
├── pings Unix socket to detect core alive vs. crashed vs. never installed
├── fires UserNotifications on import delta
└── sends commands over the socket (Run Ingest / Run Outgest, Verify Card, Retry Backup, …)
```

See `docs/PROTOCOL.md` for the frozen core↔frontend contract (IPC shapes,
DB schema, log format) and `docs/ROADMAP.md` for what's built vs. planned.

### Development

```bash
cd core && go test ./... -race     # Go tests
cd .. && make test                 # + Xcode tests
cd core && make reset              # reset test environment
```

No test requires `exiftool`, `diskutil`, `pmset`, `pgrep`, or `rclone` on
`PATH` — all external binaries use injectable paths, and tests substitute
fake shell scripts. See `CLAUDE.md` for the conventions this repo follows.
