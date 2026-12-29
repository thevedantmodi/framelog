# Release Runbook

1. Merge a `fix:` or `feat:` PR. GitHub picks the version, tests it and tags it.
2. On your Mac, run `make publish`. It builds that version and makes it public.

Away from your Mac, such as on your phone, let GitHub build it instead: see
[Publishing from GitHub](#publishing-from-github).

---

## Versions (on merge)

After every merge to `main`, `.github/workflows/auto-release.yml` looks at the
titles of all PRs merged since the last version tag. The highest one wins:

| PR title | Version |
|---|---|
| `fix:` / `perf:` | patch (0.21.0 → 0.21.1) |
| `feat:` | minor (0.21.0 → 0.22.0) |
| `docs:` / `test:` / `chore:` / `ci:` / `refactor:` / anything else | none |
| any type with `!`, e.g. `feat!:` | none — release it by hand |

It then runs the Go tests, commits the new `VERSION` and tags it. **Nothing is
public yet**: Homebrew and the Releases page change only when you publish. A PR
that changes the app also gets a "Swift tests" check. It needs one of GitHub's
Macs, so it can be slow to start; on your own Mac `make test-swift` is quicker.

You can merge several PRs before publishing. Each gets its own version tag, and
publishing the newest one releases them all.

- **Hold a PR back:** add the `no-release` label before merging. Its code still
  ships with the next version, whichever PR causes that.
- **Version a held PR on its own:** remove the label, then run "Version on
  merge" from the Actions tab.
- **Breaking changes** stop automatic versions until you run `make bump`. Every
  later release would contain them too.
- **Several merges close together** can end up in one version.
- **A failed test** means no version. The next merge or a manual run tries again.
- The version commit is pushed by `github-actions[bot]`. If you protect `main`,
  it must be allowed to push there.

---

## Publishing from your Mac

```bash
DRY_RUN=1 make publish   # test and build only, change nothing on GitHub
make publish             # the same, then asks before publishing
```

It takes the newest version tag, builds it from a clean copy (local edits are
never included), and runs the Go **and** Swift tests. Then it creates the GitHub
Release and updates the Homebrew tap. It needs Xcode and `gh auth login`; it does
not use `TAP_TOKEN`.

- It signs the app and the core with the keychain's "Apple Development"
  certificate (free), so macOS keeps their permissions across updates.
  `SIGN_IDENTITY=- make publish` skips it. This is not notarization, so the
  `xattr` step is still needed. The certificate's name, including the Apple ID's
  email, can be read from the published app. The certificate lasts a year; make a
  new one in Xcode. GitHub builds (`release.yml`) are not signed, so macOS asks
  again after installing one.
- It never picks a version. Merge a PR or run `make bump` first. Straight after a
  merge it waits until GitHub has tagged the new version.
- It can't publish twice. If you also started a build on GitHub and it is still
  waiting for a Mac, it is cancelled first; if it is already building,
  `make publish` stops and lets it finish.
- If something fails halfway, run it again. When the release already exists, only
  the Homebrew tap is checked and updated.

`scripts/publish.sh` repeats the build and publish steps of `release.yml`, so
change both together.

---

## Publishing from GitHub

For when you're not at your Mac. It is slower, because it waits for one of
GitHub's Macs, and GitHub gives up if none is free for a while.

1. Wait until "Version on merge" has finished, so the new tag exists.
2. Open `github.com/thevedantmodi/framelog/actions/workflows/release.yml` in a
   browser and press **Run workflow**. Leave the tag empty for the newest version.

It refuses a version that is already published. If a build fails, press "Re-run
failed jobs". If the release exists but Homebrew is behind, run `make publish` on
your Mac: it then only updates the tap.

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

Then run `make publish`, or start `.github/workflows/release.yml` on GitHub. The
workflow:

1. Verifies the tag matches `VERSION` (fails fast if they diverge)
2. Builds `framelogd` with `-ldflags "-X main.Version=<VERSION>"`
3. Runs the Swift tests, then builds `Framelog.app` with `MARKETING_VERSION=<VERSION>` (unsigned)
4. Bundles `framelogd` into `Framelog.app/Contents/MacOS/`
5. Creates `Framelog-<VERSION>.dmg`
6. Opens a GitHub Release and uploads the DMG. If the tag contains
   `docs/release-notes/<VERSION>.md`, that file is the whole text of the notes,
   so merge it before tagging. Otherwise the notes are the install instructions
   followed by GitHub's generated "What's Changed" list of PRs merged since the
   previous release (`--generate-notes`), so give PRs titles that read well as
   release notes.
7. Updates the Homebrew tap: rewrites `version` and `sha256` in
   `Casks/framelog.rb` in `homebrew-framelog` and pushes (needs the
   `TAP_TOKEN` secret)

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
