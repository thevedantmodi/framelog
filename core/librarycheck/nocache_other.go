//go:build !darwin

package librarycheck

import "os"

func noCache(*os.File) {}
