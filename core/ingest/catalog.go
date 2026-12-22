package ingest

import (
	"errors"
	"fmt"
	"io/fs"
	"syscall"
	"time"

	"github.com/thevedantmodi/framelog/core/backup"
	"github.com/thevedantmodi/framelog/core/db"
	"github.com/thevedantmodi/framelog/core/logging"
)

// snapshotCatalog saves a dated copy of the catalog on the backup drive after
// a photo backup. A problem is logged and returned as a plain sentence ("" =
// saved) for the panel's warning. That is all it does: the photos are already
// backed up, so it must not turn that backup into a failure, make it pending,
// or affect a card's verdict. The next backup tries again anyway.
func (p *Pipeline) snapshotCatalog(backupPath string) (problem string) {
	var res backup.CatalogResult
	catalogPath, err := db.FilePath(p.DB)
	if err == nil {
		res, err = backup.SnapshotCatalog(catalogPath, backupPath, time.Now())
	}
	switch {
	case err != nil:
		problem = explainCatalogError(err, backup.IsDriveMounted(backupPath))
		p.Logger.Log(logging.PrefixBackup, fmt.Sprintf(
			"WARN catalog snapshot failed (photo backup and earlier snapshots are not affected): %v", err))
	case res.Unchanged:
		p.Logger.Log(logging.PrefixBackup, "catalog unchanged since last snapshot: "+res.Path)
	default:
		p.Logger.Log(logging.PrefixBackup, fmt.Sprintf(
			"catalog snapshot saved: %s (%d old removed)", res.Path, res.Pruned))
	}
	if res.PruneErr != nil {
		p.Logger.Log(logging.PrefixBackup, fmt.Sprintf(
			"WARN could not remove old catalog snapshots: %v", res.PruneErr))
	}
	return problem
}

// explainCatalogError turns a snapshot failure into the sentence the panel
// shows. The log has the full error.
func explainCatalogError(err error, mounted bool) string {
	switch {
	case errors.Is(err, backup.ErrCatalogUnreadable):
		return "The catalog on this Mac couldn't be copied"
	case !mounted:
		return "Backup drive was disconnected"
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return "Backup drive is full"
	case errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.EROFS):
		return "Backup drive doesn't allow writing"
	default:
		return "It couldn't be saved to the backup drive"
	}
}
