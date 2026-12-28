#!/usr/bin/env bash
# Framelog's copy of the upload protocol fixtures, which Photo Maps owns.
#   scripts/sync-contract.sh [path-to-photo-maps]          copy them in
#   scripts/sync-contract.sh --check [path-to-photo-maps]  fail if they differ
set -euo pipefail

check=0
if [[ ${1:-} == --check ]]; then check=1; shift; fi
root="$(cd "$(dirname "$0")/.." && pwd)"
src="${1:-$root/../photo-maps}/contract/upload"
dst="$root/core/upload/testdata/contract"

if [[ ! -d $src ]]; then
  echo "no fixtures at $src" >&2
  exit 2
fi
if (( check )); then
  diff -r "$src" "$dst" || { echo "Upload fixtures differ from Photo Maps. Run scripts/sync-contract.sh" >&2; exit 1; }
else
  rm -rf "$dst"
  cp -R "$src" "$dst"
fi
