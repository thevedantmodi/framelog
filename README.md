<img src="assets/framelog-graphite-256.png" width="96" alt="Framelog icon">

# Framelog

**Keeps your photos organized, so you can keep shooting.**

Framelog lives in your Mac's menu bar. Insert a card and it imports your new
photos and videos, files them by date, and backs them up to a drive you choose.
Then it checks them against the card and tells you whether the card is
**safe to format**.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/panel-dark.png">
  <img src="assets/panel-light.png" alt="Framelog’s panel three times: 76 new files found on a card, backing them up, and the card is safe to format">
</picture>

[Install](#install) · [How it works](#how-it-works) ·
[Is my card safe to format?](#is-my-card-safe-to-format) ·
[Release notes](https://github.com/thevedantmodi/framelog/releases)

## Why Framelog

- **Format without worrying.** Framelog checks the contents of your files, not
  just their names or how many there are. Every card gets a receipt showing where
  each file went.
- **Import without sorting.** Insert the card, sit back, and relax. New files are
  filed by date, ones you already have are skipped, and each file is given an
  informative name:

  ```
  YYYYMMDD_HHMMSS_<8-character-hash>
  ```
- **Keep a second copy.** Choose an external drive and every import is backed up
  to it. Changing or deleting a photo on your Mac never changes its backup. (Only
  **Remove photos** and **Repair** can, if you ask them to.)
- **Catch damaged files.** Once a month, Framelog reads your whole library and its
  backup again. If a file has gone bad, it can replace it with your other copy.
- **Use the editor you like.** Your photos are just files in ordinary folders,
  ready for Lightroom or any other app. Exports are automatically sorted too!

It imports RAW files from Sony, Canon, Nikon, Fujifilm, OM System and Panasonic
cameras, plus DNG, JPEG, HEIF and video. Need another type? Add it in
**Settings → File types**.

## How it works

1. **Choose a backup drive (optional).** Plug in an external drive and pick it under
   **Settings → Backup drive**. Framelog backs up every import to it.
2. **Insert a card.** Framelog finds what's new and copies it to
   `~/Photos/originals/`.
3. **Wait for the green ring.** Your files are checked in your library, and on your
   backup drive if you set one up. Green means you can format the card, and Framelog will alert you
   to any failures.
4. **Edit and export.** Save exports to `~/Photos/processed/` and Framelog files
   them by year and month.

## Install

Framelog needs a Mac with Apple silicon (M1 or later), macOS 26.4 or later, and
[Homebrew](https://brew.sh).

```bash
brew tap thevedantmodi/framelog
brew install --cask framelog
xattr -dr com.apple.quarantine /Applications/Framelog.app
```

The last line lets macOS open the app, which isn't signed with a paid Apple
Developer account.

Open **Framelog**, click its menu bar icon (a small lens), then **Install
core**. This starts the background part of Framelog, which also runs at login.

<details>
<summary>Install without the Homebrew cask</summary>

1. Download the DMG from [Releases](https://github.com/thevedantmodi/framelog/releases)
   and drag `Framelog.app` to `Applications`.
2. Install the tools it needs: `brew install exiftool git rclone`
3. Run the `xattr` line above, then open the app and click **Install core**.

</details>

## Is my card safe to format?

- **Green ring, "safe to format":** every photo and video on the card is in your
  library, and on your backup drive if you set one up.
- **Amber ring, "Don't format yet":** something isn't proven safe. The reason is
  shown underneath:

| Reason | What to do |
|---|---|
| Files are not in the library yet | Click **Import**, or look in `~/Photos/inbox/failed/` |
| Not on the backup drive yet, or the drive is not connected so it can't be checked | Plug in the drive and click **Retry backup** |
| A type Framelog doesn't import | Copy those files off the card yourself |

While the card is in, **Eject** lets you take it out safely. The receipt lists every
file and where it went: click **This Mac** under the ring to open it. To check a card again, use
**Settings → Recent cards → Check inserted card**. Always format in the camera,
not on the Mac.

File types you switch off under **Settings → File types** are not imported and
don't stop a card from being "safe to format".

## Where your files are

```
~/Photos/
├── originals/YYYY/MM/DD/   your imported photos and videos
├── processed/YYYY/MM/      your exports
├── reports/                a receipt for each checked card
├── inbox/                  files waiting to be imported
│   ├── duplicates/         already in your library
│   └── failed/             couldn't be imported after 3 tries
├── catalog.db              Framelog's database; don't edit it
└── framelog.log            the log
```

### How files are named

Imported files are renamed to the date and time they were taken, plus a short code:

```
DSC00120.ARW  →  20261107_180311_3fa9c21b.arw
                 date     time   code
```

This one was taken on 7 November 2026 at 18:03:11. The code comes from the file's
contents, so two shots from the same second get different names. The original
camera name is listed on the card's receipt.

Exports keep the name you give them. Leave the date, time and code in the name so
Framelog can match the export to its original. If you export the same photo again,
both are kept: the newer one gets `-2` at the end of its name.

### If you lose the catalog

The catalog is saved to your backup drive too. If you lose it or move to a new
Mac, see [Restoring the catalog](docs/RESTORE_CATALOG.md).

## Checking your library

Disks sometimes damage files without anyone noticing. About once a month Framelog reads
every photo in your library and on your backup drive again, while your Mac is plugged in,
and compares it with what you imported. Cards always come first. Your backup drive is
checked once it has been connected for half an hour.

To check now, stop a check, or see the results, open **Settings → Library check**. If a file
is damaged and your other copy is good, click **Repair**. The damaged file goes to the
Trash. Photos you've changed in another app are listed, but left alone.

## Uploading to Photo Maps

If you run [Photo Maps](https://github.com/thevedantmodi/photo-maps), export web-size copies to
`~/Photos/processed/web/`, then open **Settings → Upload to Photo Maps**. Set the site address
and upload token once. After that a **Photo Maps** row on the main screen goes straight to
choosing exports. A photo with a title, caption, alt text,
location and date is published right away; anything less arrives as a draft to publish on the
site. The title also becomes its link. Photos already posted ask whether to replace them; ones already uploaded unchanged are
folded under **Already uploaded**, which you can expand.

`full/` and `print/` inside `processed/` are sorted by month the same way; `edits/` is yours.

## Removing photos

Click **Settings → Remove photos** and choose photos or whole folders. Framelog
shows how many you picked, then moves them to the Trash. It can remove the copies on
your backup drive too, if the drive is connected. The space is freed when you empty
the Trash.

Changed your mind? Move them from the Trash to `~/Photos/inbox/` and click **Import**.
If a card still has a photo you removed, inserting it imports that photo again.

## Edit history (optional)

Framelog can keep a git history of the edits saved in your photos' XMP sidecar
files. It's off by default, because some apps, such as Photomator, use the
sidecars instead of the photo's own metadata. To turn it on:

```bash
/Applications/Framelog.app/Contents/MacOS/framelogd xmp-sync on
```

Then click **Settings → Restart core**. To push the history to a git repository
online, set **Settings → Git remote**.

## Updating

Framelog asks GitHub once a day whether there's a new version, and shows it in the panel.
Click **Update** to copy the command to run in Terminal. To turn this off, use
**Settings → Tell me about updates**.

## Troubleshooting

- **The core stopped:** click **Settings → Restart core**, then **Reinstall core**
  if that doesn't help. The reason is in **Settings → Open log** or
  `~/Library/Logs/Framelog/crash.log`.
- **Nothing happens when I insert a card:** look for a warning at the top of
  **Settings**. You can also copy photos into `~/Photos/inbox/` and click **Import**.
- **A photo is missing:** look in `duplicates/` and `failed/` inside `~/Photos/inbox/`.
- **The backup drive shows as disconnected:** choose it again under
  **Settings → Backup drive**.

## Uninstall

```bash
/Applications/Framelog.app/Contents/MacOS/framelogd uninstall
```

Then quit Framelog and drag it to the Trash. Your photos stay where they are.

## Development

See [docs/DEVELOPING.md](docs/DEVELOPING.md).
