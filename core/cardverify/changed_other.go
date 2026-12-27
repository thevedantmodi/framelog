//go:build !darwin && !linux

package cardverify

import (
	"os"
	"time"
)

// ChangeTime falls back to the modification time where ctime isn't exposed.
func ChangeTime(fi os.FileInfo) time.Time { return fi.ModTime() }
