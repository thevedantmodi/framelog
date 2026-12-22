#!/usr/bin/env bash
# Run the Swift tests and fail if any of them fail. Extra arguments go to
# xcodebuild. Prints a short summary, or the errors and the end of the log.
set -uo pipefail
cd "$(dirname "$0")/.."

log=$(mktemp -t framelog-swift-tests)
trap 'rm -f "$log"' EXIT

if ! xcodebuild test -project menubar/menubar/menubar.xcodeproj -scheme menubar \
	-destination "platform=macOS,arch=$(uname -m)" "$@" >"$log" 2>&1; then
	grep -E "error:|^Test Case .* failed|TEST FAILED" "$log" | sort -u
	echo "--- end of the xcodebuild log"
	tail -30 "$log"
	echo "error: Swift tests failed" >&2
	exit 1
fi
# xcodebuild also succeeds when it finds no tests to run.
n=$(grep -oE "Executed [0-9]+ tests?" "$log" | grep -oE "[0-9]+" | sort -n | tail -1)
if [ "${n:-0}" -eq 0 ]; then
	tail -30 "$log"
	echo "error: no Swift tests ran" >&2
	exit 1
fi
echo "Swift: $n tests passed"
