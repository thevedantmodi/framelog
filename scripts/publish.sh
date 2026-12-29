#!/usr/bin/env bash
# Build and publish the newest version tag from this Mac. This is the normal way
# to release: run `make publish` after merging. (Away from the Mac, start
# release.yml on GitHub instead.)
#
#   DRY_RUN=1 make publish    test and build only; change nothing on GitHub
#
# The app is signed with the keychain's "Apple Development" certificate (free),
# so macOS doesn't ask for permissions again after every update. SIGN_IDENTITY
# picks another one; SIGN_IDENTITY=- publishes without a certificate.
#
# It never picks a version: merging a PR (auto-release.yml) or `make bump` does
# that and pushes the tag. If GitHub is still doing so, this waits for it. Only the build and publish steps of release.yml run
# here. Keep the two in step.
#
# Safe to run again: if the GitHub release exists, only the tap is checked.
set -euo pipefail

REPO=thevedantmodi/framelog
TAP=thevedantmodi/homebrew-framelog
DRY_RUN=${DRY_RUN:-}

say() { printf '\n==> %s\n' "$*"; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }

cd "$(dirname "$0")/.."
for tool in gh git go xcodebuild hdiutil codesign security; do
	command -v "$tool" >/dev/null || die "$tool is not installed"
done
for r in "$REPO" "$TAP"; do
	[ "$(gh api "repos/$r" --jq .permissions.push)" = true ] ||
		die "gh can't push to $r (try: gh auth login)"
done

SIGN_IDENTITY=${SIGN_IDENTITY:-$(security find-identity -v -p codesigning |
	awk '/"Apple Development: / && !h { h = $2 } END { print h }')}
[ -n "$SIGN_IDENTITY" ] ||
	die "no valid Apple Development certificate (make one in Xcode, or use SIGN_IDENTITY=-)"

# Right after a merge GitHub is still testing and tagging the new version.
# Publishing now would find only the version before it.
versioning() {
	gh api "repos/$REPO/actions/workflows/auto-release.yml/runs?branch=main&per_page=20" \
		--jq '[.workflow_runs[] | select(.status != "completed")] | length'
}
n=$(versioning)
if [ "$n" != 0 ]; then
	say "Waiting for GitHub to tag the version you just merged"
	for _ in $(seq 60); do
		sleep 10
		n=$(versioning)
		[ "$n" != 0 ] || break
	done
	[ "$n" = 0 ] || die "GitHub is still working on it after 10 minutes; see https://github.com/$REPO/actions"
fi

git fetch --quiet --tags origin
TAG=$(git ls-remote --tags --refs origin 'v*' | sed 's|.*refs/tags/||' |
	grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | sort -t. -k1.2,1n -k2,2n -k3,3n | tail -1)
[ -n "$TAG" ] || die "no version tag on GitHub"
V=${TAG#v}
COMMIT=$(git rev-parse "$TAG^{commit}")
git merge-base --is-ancestor "$COMMIT" origin/main || die "$TAG is not on main"
[ "$(git show "$TAG:VERSION")" = "$V" ] || die "$TAG does not match its VERSION file"

WORK=$(mktemp -d -t framelog-publish)
SRC=$WORK/src
cleanup() {
	git worktree remove --force "$SRC" 2>/dev/null || true
	rm -rf "$WORK"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

# Prints "found" or "none". Anything but a clear "not found" stops the script:
# a network error must never look like "not published yet".
release_state() {
	local out
	if out=$(gh api "repos/$REPO/releases/tags/$TAG" --jq .tag_name 2>&1); then
		echo found
	elif printf '%s' "$out" | grep -q 'HTTP 404'; then
		echo none
	else
		die "could not ask GitHub about $TAG: $out"
	fi
}

# The SHA-256 GitHub reports for the published DMG.
published_sha() {
	gh api "repos/$REPO/releases/tags/$TAG" \
		--jq ".assets[] | select(.name == \"Framelog-$V.dmg\") | .digest" | sed 's/^sha256://'
}

# Unfinished runs of release.yml, which someone started by hand.
github_runs() {
	gh api "repos/$REPO/actions/workflows/release.yml/runs?per_page=20" \
		--jq '.workflow_runs[] | select(.status != "completed") | .id'
}

# True once a GitHub machine has picked up the build in run $1.
is_building() {
	local n
	n=$(gh api "repos/$REPO/actions/runs/$1/jobs" \
		--jq '[.jobs[] | select((.name | test("(^|/ )release$")) and .status == "in_progress")] | length')
	[ "$n" != 0 ]
}

stop_if_github_is_building() {
	local runs id
	runs=$(github_runs)
	for id in $runs; do
		if is_building "$id"; then
			die "GitHub is building $TAG right now, so let it finish:
  https://github.com/$REPO/actions/runs/$id"
		fi
	done
}

# Only rewrites version and sha256, like release.yml.
update_tap() {
	local sha=$1 dir=$WORK/tap
	[[ $sha =~ ^[0-9a-f]{64}$ ]] || die "no checksum for Framelog-$V.dmg on the $TAG release"
	gh repo clone "$TAP" "$dir" -- --quiet
	sed -i '' -e "s/version \".*\"/version \"$V\"/" -e "s/sha256 \".*\"/sha256 \"$sha\"/" \
		"$dir/Casks/framelog.rb"
	if git -C "$dir" diff --quiet; then
		say "Homebrew already has $V"
		return
	fi
	if [ -n "$DRY_RUN" ]; then
		say "Dry run: would update the Homebrew tap to $V"
		return
	fi
	git -C "$dir" commit --quiet -m "framelog $V" Casks/framelog.rb
	git -C "$dir" push --quiet
	say "Updated the Homebrew tap to $V"
}

finish_published() {
	say "$TAG is already on GitHub; checking Homebrew"
	# GitHub's own run may be about to update the tap.
	stop_if_github_is_building
	update_tap "$(published_sha)"
	exit 0
}

state=$(release_state)
[ "$state" = none ] || finish_published
stop_if_github_is_building

say "Testing and building Framelog $V"
# A clean copy of the tag, so local edits can't end up in a release.
git worktree add --quiet --detach "$SRC" "$TAG"

step() { # name, command...: run in the background, keep the output in a log
	local name=$1
	shift
	("$@") >"$WORK/$name.log" 2>&1 &
}
go_tests() { cd "$SRC/core" && go vet ./... && go test ./... -race; }
swift_tests() { "$SRC/scripts/test-swift.sh" -derivedDataPath "$WORK/dd-test"; }
build_dmg() {
	# cd, not make -C: the Makefile uses $(PWD).
	cd "$SRC" && make dmg SIGN_IDENTITY="$SIGN_IDENTITY" XCODE_EXTRA_FLAGS="-derivedDataPath $WORK/dd-build CODE_SIGN_IDENTITY= CODE_SIGNING_REQUIRED=NO CODE_SIGNING_ALLOWED=NO"
}
step go-tests go_tests; p1=$!
step swift-tests swift_tests; p2=$!
step build build_dmg; p3=$!
failed=
check() { # pid, name
	if wait "$1"; then
		echo "  ok      $2"
	else
		echo "  FAILED  $2"
		tail -40 "$WORK/$2.log"
		failed=1
	fi
}
check $p1 go-tests
check $p2 swift-tests
check $p3 build
[ -z "$failed" ] || die "nothing was published"

APP=$SRC/build/app/Framelog.app
DMG=$SRC/build/Framelog-$V.dmg
[ "$("$APP/Contents/MacOS/framelogd" --version)" = "$V" ] || die "the built core is not version $V"
[ "$(defaults read "$APP/Contents/Info" CFBundleShortVersionString)" = "$V" ] ||
	die "the built app is not version $V"
# A tag from before the Makefile could sign would come out unsigned.
if [ "$SIGN_IDENTITY" != - ]; then
	codesign --verify --strict -R='anchor apple generic' "$APP" ||
		die "the built app is not signed (SIGN_IDENTITY=- publishes it anyway)"
fi
# macOS can hold a new disk image for a moment ("Resource temporarily
# unavailable"), so only that error is worth another try.
for try in $(seq 15); do
	if out=$(hdiutil verify "$DMG" 2>&1); then break; fi
	case $out in *"temporarily unavailable"*) ;; *) try=15 ;; esac
	[ "$try" -lt 15 ] || die "the DMG did not pass its check: $out"
	sleep 2
done
SHA=$(shasum -a 256 "$DMG" | cut -d' ' -f1)
echo "  Framelog-$V.dmg  $SHA"

# Notes written for this version win; otherwise GitHub lists the merged PRs.
NOTES=$SRC/docs/release-notes/$V.md
if [ -s "$NOTES" ]; then
	notes=(--notes-file "$NOTES")
	echo "  release notes: docs/release-notes/$V.md"
else
	notes=(--generate-notes --notes "## Install

\`\`\`bash
brew tap thevedantmodi/framelog
brew install --cask framelog
xattr -dr com.apple.quarantine /Applications/Framelog.app
open /Applications/Framelog.app
\`\`\`

Or download \`Framelog-$V.dmg\` below and drag \`Framelog.app\` to \`/Applications\`, then run the last two commands. They are needed because this app is not notarized by Apple.")
	echo "  release notes: automatic (no docs/release-notes/$V.md in $TAG)"
fi

# GitHub may have caught up while this Mac was building.
state=$(release_state)
[ "$state" = none ] || finish_published
stop_if_github_is_building
runs=$(github_runs)

if [ -n "$DRY_RUN" ]; then
	for id in $runs; do echo "  would cancel GitHub's waiting run $id"; done
	say "Dry run: Framelog $V is ready, and nothing was published"
	exit 0
fi

read -r -p "Publish Framelog $V to everyone? [y/N] " answer || answer=
case $answer in y | Y | yes) ;; *) die "stopped; nothing was published" ;; esac

# Cancel GitHub's waiting build and be sure it is over, so only one of the two
# can publish.
stop_if_github_is_building
runs=$(github_runs)
for id in $runs; do
	say "Cancelling GitHub's waiting run $id"
	gh run cancel "$id" --repo "$REPO" || true # it may just have finished
done
for _ in $(seq 30); do
	runs=$(github_runs)
	[ -n "$runs" ] || break
	sleep 3
done
[ -z "$runs" ] || die "GitHub's run is still active; nothing was published. Try again in a minute"
state=$(release_state)
[ "$state" = none ] || finish_published

say "Publishing $TAG"
gh release create "$TAG" "$DMG" --repo "$REPO" --verify-tag --title "Framelog $V" "${notes[@]}"
[ "$(published_sha)" = "$SHA" ] || die "the uploaded DMG does not match the one built here; Homebrew was not updated"
update_tap "$SHA"
say "Framelog $V is published: https://github.com/$REPO/releases/tag/$TAG"
