#!/bin/bash
# Tests for next-version.sh. Run: scripts/next-version_test.sh
set -uo pipefail
cd "$(dirname "$0")"
fails=0
check() { # name, want, input lines
  local got
  got=$(printf "$3" | ./next-version.sh 0.21.3 2>/dev/null) || got="exit $?"
  if [ "$got" != "$2" ]; then
    echo "FAIL $1: got '$got', want '$2'"
    fails=$((fails + 1))
  fi
}
check "fix is patch" 0.21.4 'false\tfix(backup): x\n'
check "perf is patch" 0.21.4 'false\tperf: x\n'
check "feat is minor and resets patch" 0.22.0 'false\tfeat(menubar,ipc): x\n'
check "highest wins, feat last" 0.22.0 'false\tfix: x\nfalse\tfeat: y\n'
check "highest wins, feat first" 0.22.0 'false\tfeat: y\nfalse\tfix: x\n'
check "earlier fix still released by a docs merge" 0.21.4 'false\tdocs: x\nfalse\tfix: y\n'
check "docs, test, chore, ci, refactor" "" \
  'false\tdocs: x\nfalse\ttest: x\nfalse\tchore: x\nfalse\tci: x\nfalse\trefactor: x\n'
check "no type" "" 'false\tAdd a feature\n'
check "unknown type" "" 'false\txmpwatcher: make Stop wait\n'
check "held" "" 'true\tfeat: x\n'
check "held PR does not raise the level" 0.21.4 'true\tfeat: x\nfalse\tfix: y\n'
check "breaking blocks everything" "" 'false\tfix: x\nfalse\tfeat(ipc)!: y\n'
check "held breaking still blocks" "" 'true\tfeat!: y\nfalse\tfix: x\n'
check "no PRs" "" ''
check "last line without newline" 0.21.4 'false\tfix: x'
check "title is data, not code" 0.21.4 'false\tfix: $(touch pwned) `id` ; exit 9\n'
[ ! -e pwned ] || { echo "FAIL title was executed"; fails=$((fails + 1)); }
./next-version.sh nonsense </dev/null >/dev/null 2>&1 && { echo "FAIL bad version accepted"; fails=$((fails + 1)); }
[ $fails = 0 ] && echo "next-version: all tests passed"
exit $((fails > 0))
