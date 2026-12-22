package config

import "regexp"

// PartialGlob matches every name PartialName returns, in the pattern syntax
// rclone's --exclude uses. Backups skip these files.
const PartialGlob = ".framelog-partial-*.tmp"

// partialRE is deliberately narrower than PartialGlob: a file is only ever
// deleted as our own leftover when the whole name has the shape PartialName
// gives a library file (YYYYMMDD_HHMMSS_<hash8><ext>).
var partialRE = regexp.MustCompile(`^\.framelog-partial-\d{8}_\d{6}_[0-9a-f]{8}\.[a-z0-9]{1,10}\.tmp$`)

// PartialName is the temporary name ingest writes a library file under, in
// the file's own folder, until the copy is complete and synced. Its extension
// is ".tmp", so no watcher or file-type filter picks it up.
func PartialName(libraryName string) string {
	return ".framelog-partial-" + libraryName + ".tmp"
}

// IsPartialName reports whether name is an unfinished library copy made by
// ingest, and therefore safe to delete when no import is running.
func IsPartialName(name string) bool { return partialRE.MatchString(name) }
