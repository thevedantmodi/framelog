package db

import (
	"database/sql"
	"time"
)

// States of a photo's copy in copy_checks (PROTOCOL.md §15).
const (
	CopyOK      = "ok"
	CopyDamaged = "damaged" // wrong contents, though nothing has saved to the file since import
	CopyChanged = "changed" // another app has saved to the file since import
	CopyMissing = "missing"
)

// PlaceLibrary is the library in copy_checks.place. Any other place is the
// folder on a backup drive that mirrors it.
const PlaceLibrary = "library"

// LibraryCopy is a photo as the library check needs it.
type LibraryCopy struct {
	Hash, ImportedPath, ImportTimestamp string
	// The previous check, "" when there was none.
	LastState, LastCheckedAt string
}

// DueCopies lists the photos whose copy at place was never checked, was last
// checked before cutoff, or was asked for (RequestCopyChecks), oldest check first.
// Damaged and missing copies are due again after a day: a loose cable can look
// like a bad file.
func DueCopies(db *sql.DB, place string, now, cutoff time.Time) ([]LibraryCopy, error) {
	rows, err := db.Query(`
SELECT p.hash, p.imported_path, COALESCE(p.import_timestamp, ''), COALESCE(c.state, ''), COALESCE(c.checked_at, '')
FROM photos p LEFT JOIN copy_checks c ON c.hash = p.hash AND c.place = ?
WHERE COALESCE(p.imported_path, '') != '' AND (c.hash IS NULL OR c.due = 1 OR c.checked_at < ?
       OR (c.state IN ('damaged', 'missing') AND c.checked_at < ?))
ORDER BY COALESCE(c.checked_at, ''), p.imported_path`, place,
		cutoff.UTC().Format(time.RFC3339), now.Add(-24*time.Hour).UTC().Format(time.RFC3339))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LibraryCopy
	for rows.Next() {
		var c LibraryCopy
		if err := rows.Scan(&c.Hash, &c.ImportedPath, &c.ImportTimestamp, &c.LastState, &c.LastCheckedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// RequestCopyChecks makes every copy due now. Kept in the catalog so a check the
// user asked for carries on after a restart.
func RequestCopyChecks(db *sql.DB) error {
	_, err := db.Exec("UPDATE copy_checks SET due = 1")
	return err
}

// SetCopyState records the result of checking one copy.
func SetCopyState(db *sql.DB, hash, place, state string, at time.Time) error {
	_, err := db.Exec(`INSERT OR REPLACE INTO copy_checks (hash, place, checked_at, state, due) VALUES (?, ?, ?, ?, 0)`,
		hash, place, at.UTC().Format(time.RFC3339), state)
	return err
}

// OldestCopyCheck returns when the copy at place checked longest ago was
// checked, or "" while some copy has never been.
func OldestCopyCheck(db *sql.DB, place string) (string, error) {
	var at string
	err := db.QueryRow(`
SELECT COALESCE(MIN(COALESCE(c.checked_at, '')), '')
FROM photos p LEFT JOIN copy_checks c ON c.hash = p.hash AND c.place = ?
WHERE COALESCE(p.imported_path, '') != ''`, place).Scan(&at)
	return at, err
}

// ForgetMissingCopies drops the "missing" results at place, after a backup has
// copied whatever was missing there.
func ForgetMissingCopies(db *sql.DB, place string) error {
	_, err := db.Exec("DELETE FROM copy_checks WHERE place = ? AND state = 'missing'", place)
	return err
}

// CopyProblem is a copy whose last check did not end "ok".
type CopyProblem struct {
	Hash, ImportedPath, Place, State string
	// Repairable is true for a damaged copy whose other copy was good when last
	// checked, or was never checked. RepairPhotos reads it again either way.
	Repairable bool
}

// CopyProblems lists up to limit problems in the library and at backupPlace,
// damaged ones first. limit < 0 lists all. A photo that is gone from both places
// is listed once.
func CopyProblems(db *sql.DB, backupPlace string, limit int) ([]CopyProblem, error) {
	rows, err := db.Query(`
SELECT p.hash, p.imported_path, c.place, c.state, COALESCE(o.state, '')
FROM copy_checks c JOIN photos p ON p.hash = c.hash
LEFT JOIN copy_checks o ON o.hash = c.hash AND o.place = CASE c.place WHEN 'library' THEN ?1 ELSE 'library' END
WHERE c.state != 'ok' AND c.place IN ('library', ?1)
  AND NOT (c.state = 'missing' AND c.place != 'library' AND COALESCE(o.state, '') = 'missing')
ORDER BY CASE c.state WHEN 'damaged' THEN 0 WHEN 'missing' THEN 1 ELSE 2 END, p.imported_path, c.place
LIMIT ?2`, backupPlace, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CopyProblem
	for rows.Next() {
		var c CopyProblem
		var other string
		if err := rows.Scan(&c.Hash, &c.ImportedPath, &c.Place, &c.State, &other); err != nil {
			return nil, err
		}
		c.Repairable = backupPlace != "" && c.State == CopyDamaged && (other == CopyOK || other == "")
		out = append(out, c)
	}
	return out, rows.Err()
}
