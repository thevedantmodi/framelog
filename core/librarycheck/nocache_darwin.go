package librarycheck

import (
	"os"
	"syscall"
)

// noCache asks macOS to read f from the disk itself: a copy still in memory
// says nothing about the disk, and a whole library would push out everything
// other apps have cached.
func noCache(f *os.File) {
	syscall.Syscall(syscall.SYS_FCNTL, f.Fd(), syscall.F_NOCACHE, 1) //nolint:errcheck — best effort
}
