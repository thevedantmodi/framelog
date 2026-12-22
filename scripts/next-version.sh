#!/bin/bash
# Decides the next version from the PRs merged since the last release.
#
#   next-version.sh <current version>  < PRs
#
# Each input line is one merged PR: "<held>\t<title>", where held is "true"
# when it carries the no-release label. Prints the next version, or nothing
# when there is nothing to release; the reason goes to stderr.
#
#   fix: / perf:   patch      feat:   minor      anything else   no release
#   type!:         no release — a breaking change is released by hand, and
#                  blocks automatic releases until then, held or not
set -euo pipefail

current=$1
if ! [[ $current =~ ^([0-9]+)\.([0-9]+)\.([0-9]+)$ ]]; then
  echo "error: bad current version: $current" >&2
  exit 1
fi
major=${BASH_REMATCH[1]} minor=${BASH_REMATCH[2]} patch=${BASH_REMATCH[3]}

title_re='^([a-z]+)(\([^)]*\))?(!?): '
level=none
while IFS=$'\t' read -r held title || [ -n "${held:-}" ]; do
  if ! [[ $title =~ $title_re ]]; then
    echo "no release for (not a 'type: summary' title): $title" >&2
    continue
  fi
  type=${BASH_REMATCH[1]} bang=${BASH_REMATCH[3]}
  if [ -n "$bang" ]; then
    echo "breaking change, release by hand with 'make bump': $title" >&2
    exit 0
  fi
  if [ "$held" = true ]; then
    echo "held by no-release label: $title" >&2
    continue
  fi
  case $type in
    feat) level=minor ;;
    fix | perf) [ "$level" = minor ] || level=patch ;;
  esac
done

case $level in
  minor) echo "$major.$((minor + 1)).0" ;;
  patch) echo "$major.$minor.$((patch + 1))" ;;
  none) echo "nothing to release" >&2 ;;
esac
