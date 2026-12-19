//go:build !darwin && !linux

package cardverify

import (
	"os"
	"time"
)

// changeTime falls back to the modification time where ctime isn't exposed.
func changeTime(fi os.FileInfo) time.Time { return fi.ModTime() }
