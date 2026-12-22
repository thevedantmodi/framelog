# Developing Framelog

Framelog is a Go daemon (`framelogd`, in `core/`) and a Swift menu bar app
(`Framelog.app`, in `menubar/`). They talk over a Unix socket.

- [PROTOCOL.md](PROTOCOL.md): the contract between the two (commands, database, log format)
- [RELEASE_RUNBOOK.md](RELEASE_RUNBOOK.md): how releases work. Merging a `fix:` or `feat:` PR tags a version; `make publish` releases it.
- [ROADMAP.md](ROADMAP.md): what's built and what's planned
- [CLAUDE.md](../CLAUDE.md): code conventions and the reasons behind odd-looking choices

## Build and test

From the repo root:

```bash
make build        # daemon + app
make test         # Go tests (race detector) + Swift tests
make release      # build everything and create build/Framelog-<version>.dmg
make clean        # remove build artefacts
```

`make build-go`, `make build-swift`, `make test-go` and `make test-swift` run one half.

The Go tests don't need `exiftool`, `rclone` or the macOS tools installed;
they use fake scripts instead.

## Run the daemon

```bash
cd core
make build
./framelogd run          # in the foreground
./framelogd install      # as a login agent
./framelogd uninstall
```

> **Warning:** `make reset` and `make clean` inside `core/` delete your real
> `~/Photos/inbox`, `originals` and `processed` folders and the catalog. Only
> use them on a Mac with no photos you care about. `make clean` in the repo
> root is safe.

## Try it without a card

```bash
cd core && make sim
```

This runs the real pipeline against a generated Sony card in a throwaway
folder. It covers cases such as a full or unplugged backup drive and a
corrupted file, and prints whether Framelog decided correctly.

Pass options with `ARGS`, e.g. `make sim ARGS="-v -keep"`:

- `-v`: show the log as it's written
- `-real-rclone`: use your installed rclone
- `-keep`: keep the sandbox afterwards

## How it fits together

```
framelogd
├── SD card watcher   card inserted → copy new files to inbox/
├── ingest            hash → skip duplicates → rename → originals/ → catalog → backup
├── card check        compare the card with the library and the backup drive
├── outgest watcher   exports in processed/ → YYYY/MM/
├── XMP watcher       edits → git commit → push (only with XMP sync on)
└── IPC server        Unix socket: status and commands

Framelog.app
└── polls status over the socket, shows the panel, sends notifications
```
