# Release Runbook

Merging a `fix:` or `feat:` PR releases Framelog automatically. You can also
cut a release by hand.

---

## Automatic releases (on merge)

After every merge to `main`, `.github/workflows/auto-release.yml` looks at the
titles of all PRs merged since the last version tag. The highest one wins:

| PR title | Release |
|---|---|
| `fix:` / `perf:` | patch (0.21.0 → 0.21.1) |
| `feat:` | minor (0.21.0 → 0.22.0) |
| `docs:` / `test:` / `chore:` / `ci:` / `refactor:` / anything else | none |
| any type with `!`, e.g. `feat!:` | none — release it by hand |

It then runs the Go tests, commits the new `VERSION`, tags it, and
runs `release.yml` to build and publish. There is no pause after merging, so
**try the app from the PR's branch first**. A PR that changes the app also gets a
"Swift tests" check. It needs one of GitHub's Macs, so it can be slow to start; on
your own Mac `make test-swift` is quicker. The release build runs the Swift tests
again and publishes nothing if they fail.

- **Hold a PR back:** add the `no-release` label before merging. Its code still
  ships with the next release, whichever PR causes that.
- **Release a held PR on its own:** remove the label, then run "Release on
  merge" from the Actions tab.
- **Breaking changes** stop automatic releases until you run `make bump`. Every
  later release would contain them too.
- **Several merges close together** can end up in one release.
- **A failed test** means no release. The next merge or a manual run tries again.
- **A failed build after the tag was pushed:** use "Re-run failed jobs" on that
  run. If the GitHub release already exists, only the tap is left; see step 4.
- **Stuck waiting for a machine:** publish it from your Mac; see below.
- The version commit is pushed by `github-actions[bot]`. If you protect `main`,
  it must be allowed to push there.

---

## Publishing from your Mac

The build needs one of GitHub's Macs, and the wait for one is sometimes long.
Once the version tag is pushed you can build and publish it yourself:

```bash
DRY_RUN=1 make publish   # test and build only, change nothing on GitHub
make publish             # the same, then asks before publishing
```

It takes the newest version tag, builds it from a clean copy (local edits are
never included), and runs the Go **and** Swift tests. Then it creates the GitHub
Release and updates the Homebrew tap. It needs Xcode and `gh auth login`; it does
not use `TAP_TOKEN`.

- It never picks a version. Merge a PR or run `make bump` first.
- It can't publish twice. If GitHub's build is still waiting, it is cancelled
  first; if it is already running, `make publish` stops and lets it finish.
- If something fails halfway, run it again. When the release already exists, only
  the Homebrew tap is checked and updated.
- GitHub shows the cancelled run as cancelled. That is expected.

`scripts/publish.sh` repeats the build and publish steps of `release.yml`, so
change both together.

---

## Prerequisites (one-time setup)

### Homebrew tap repo

Create a repo named **`homebrew-framelog`** on GitHub, then set it up:

```bash
git clone https://github.com/thevedantmodi/homebrew-framelog
cd homebrew-framelog
mkdir -p Casks
cp /path/to/framelog/homebrew/framelog.rb Casks/framelog.rb
git add . && git commit -m "add framelog cask" && git push
```

After the first real release, verify it works:
```bash
brew tap thevedantmodi/framelog
brew install --cask framelog
# if macOS blocks launch: xattr -dr com.apple.quarantine /Applications/Framelog.app
```

---

## Cutting a release by hand

`make bump` does steps 1 and 3 for you: it updates `main`, asks for the version,
commits, tags, and pushes.

### 1 — Bump the version

Edit `VERSION` in the repo root:

```bash
echo "0.2.0" > VERSION   # replace with the new version number
```

Version guidelines:
- **Patch** (`0.1.x`) — bug fix, no new user-visible behaviour
- **Minor** (`0.x.0`) — new feature, backwards-compatible
- **Major** (`x.0.0`) — breaking protocol or schema change

### 2 — Run tests

```bash
make test
```

It runs the Go tests (with the race detector) and the Swift tests, and stops with
an error if any fail. `make test-go` and `make test-swift` run one half. Fix any
failures before tagging.

### 3 — Commit, tag, push

```bash
git add VERSION
git commit -m "Bump version to 0.2.0"
git tag v0.2.0
git push origin main
git push origin v0.2.0
```

The tag push triggers the release CI workflow
(`.github/workflows/release.yml`). It:

1. Verifies the tag matches `VERSION` (fails fast if they diverge)
2. Builds `framelogd` with `-ldflags "-X main.Version=<VERSION>"`
3. Runs the Swift tests, then builds `Framelog.app` with `MARKETING_VERSION=<VERSION>` (unsigned)
4. Bundles `framelogd` into `Framelog.app/Contents/MacOS/`
5. Creates `Framelog-<VERSION>.dmg`
6. Opens a GitHub Release and uploads the DMG. The notes are the install
   instructions followed by GitHub's generated "What's Changed" list of PRs
   merged since the previous release (`--generate-notes`), so give PRs
   titles that read well as release notes. Edit the release afterwards to
   add a hand-written summary if you want one.
7. Updates the Homebrew tap: rewrites `version` and `sha256` in
   `Casks/framelog.rb` in `homebrew-framelog` and pushes (needs the
   `TAP_TOKEN` secret)

Monitor progress at `github.com/thevedantmodi/framelog/actions`.

### 4 — Homebrew cask (automatic)

Step 7 above updates the tap for you — check that `homebrew-framelog` got a
`framelog <VERSION>` commit. If the step failed (for example an expired
`TAP_TOKEN`), set `version` and `sha256` in the tap's `Casks/framelog.rb` by
hand; the DMG's sha256 is shown next to the asset on the release page, or run
`shasum -a 256 Framelog-<VERSION>.dmg`.

The workflow only touches those two lines. Any other cask change (a new
dependency, a new `zap` path) must be made in both the tap and
`homebrew/framelog.rb` in this repo, which is the template kept in sync with it.

### 5 — Verify the install

```bash
brew update
brew upgrade --cask framelog
# or, on a clean machine:
brew install --cask framelog
# if macOS blocks launch: xattr -dr com.apple.quarantine /Applications/Framelog.app
```

Open `Framelog.app`, click **Install Core…**, confirm the daemon starts and
the menu bar shows status.

---

## Getting the sha256 manually

If you need the sha256 without a full release (e.g. to test a local DMG):

```bash
make sha
# or:
shasum -a 256 build/Framelog-<VERSION>.dmg
```

---

## Building locally without CI

To produce a DMG on your own machine:

```bash
make release   # build Go + Swift + bundle + DMG
make sha       # print sha256
```

The DMG lands at `build/Framelog-<VERSION>.dmg`. Note that without a
Developer ID the app is unsigned; right-click → Open on first launch, or:
```bash
xattr -dr com.apple.quarantine /Applications/Framelog.app
```

---

## Rollback

If a release is broken:

1. Delete the GitHub release and tag:
   ```bash
   gh release delete v0.2.0 --yes
   git push --delete origin v0.2.0
   git tag -d v0.2.0
   ```
2. Revert `VERSION` and push a new tag for the previous good version.
3. In `homebrew-framelog`, revert `Casks/framelog.rb` to the previous
   version + sha256 and push.

Users who already upgraded will need to download the previous DMG from
GitHub Releases and reinstall manually.
