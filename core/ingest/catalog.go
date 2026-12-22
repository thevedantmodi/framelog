package ingest

import (
	"fmt"
	"time"

	"github.com/thevedantmodi/framelog/core/backup"
	"github.com/thevedantmodi/framelog/core/db"
	"github.com/thevedantmodi/framelog/core/logging"
)

// snapshotCatalog saves a dated copy of the catalog on the backup drive after
// a photo backup. It only logs: the photos are already backed up, so a problem
// here must not turn that backup into a failure, make it pending, or affect a
// card's verdict. The next backup tries again anyway.
func (p *Pipeline) snapshotCatalog(backupPath string) {
	var res backup.CatalogResult
	catalogPath, err := db.FilePath(p.DB)
	if err == nil {
		res, err = backup.SnapshotCatalog(catalogPath, backupPath, time.Now())
	}
	switch {
	case err != nil:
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
}
