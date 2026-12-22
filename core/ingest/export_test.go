package ingest

import "io"

// SetFileOps lets the crash tests (package ingest_test) replace the copy and
// remove steps with ones that kill the process. Compiled into tests only.
func SetFileOps(copyFn func(io.Writer, io.Reader) (int64, error), removeFn func(string) error) {
	copyData, removeFile = copyFn, removeFn
}
