//go:build linux

package cardverify

import (
	"os"
	"syscall"
	"time"
)

// changeTime is the file's ctime (last change to its contents or metadata).
func changeTime(fi os.FileInfo) time.Time {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return time.Unix(st.Ctim.Sec, st.Ctim.Nsec)
	}
	return fi.ModTime()
}
