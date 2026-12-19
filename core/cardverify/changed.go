package cardverify

import (
	"os"
	"time"
)

// changedSince reports whether a file may have been written after t: its
// modification time or its status-change time (ctime) is not safely before
// t. ctime matters because apps that save by writing a new file and swapping
// it in can carry the old modification time over, but the swap always sets
// a fresh ctime. Erring towards "changed" only costs a full re-read.
//
// t comes from card_reports.started_at, stored rounded down to the second,
// so anything strictly before it was written before the check began. A copy
// written in that same second (the import or backup just before the check)
// counts as changed and is re-hashed once by the next check.
func changedSince(fi os.FileInfo, t time.Time) bool {
	return !fi.ModTime().Before(t) || !changeTime(fi).Before(t)
}
