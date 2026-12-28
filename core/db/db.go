// Package db manages the SQLite catalog that is the single source of truth for
// the photo library. Schema is frozen in PROTOCOL.md §1 — any change there
// must land in the same commit as a change here.
//
// Driver choice: github.com/mattn/go-sqlite3 (CGo binding to the SQLite
// amalgamation). The pure-Go alternative (modernc.org/sqlite) avoids CGo but
// adds a ~4 MB binary and is less battle-tested at WAL concurrency. CGo is
// already acceptable here — the core binary is macOS-only and built via a
// normal toolchain, never cross-compiled. If that changes, swap drivers behind
// this package boundary without touching callers.
package db

import (
	"database/sql"
	"fmt"
	"regexp"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3" // registers the "sqlite3" driver
)

// hash8RE matches an underscore-prefixed 8-hex-char segment immediately before
// the file extension, e.g. "_a1b2c3d4" in "20260622_140311_a1b2c3d4.jpg".
// This is the hash prefix ingest embeds in every originals filename (PROTOCOL.md §1).
var hash8RE = regexp.MustCompile(`(?i)_([0-9a-f]{8})\.[^.]+$`)

// ExtractHashPrefix returns the 8-hex-char hash segment embedded in a filename
// (e.g. "20260622_140311_a1b2c3d4.jpg" -> "a1b2c3d4", true), or ("", false) if
// no such segment is present. Filenames without one are a normal case — callers
// should treat false as "nothing to do here," not log it as a problem.
// The returned prefix is always lower-cased for consistent DB lookups.
func ExtractHashPrefix(filename string) (string, bool) {
	m := hash8RE.FindStringSubmatch(filename)
	if len(m) < 2 {
		return "", false
	}
	return strings.ToLower(m[1]), true
}

// Photo mirrors one row in the photos table. Fields map 1-to-1 with the frozen
// schema; callers set only what they have and leave the rest zero/nil.
// Nullable columns use pointer types so absent data is nil, not a zero value
// that could be mistaken for real coordinates or an unknown model string.
type Photo struct {
	Hash             string
	OriginalFilename string
	ImportedPath     string
	CameraModel      *string // nil → NULL; populated from exif.Metadata.CameraModel
	CaptureDate      string
	ImportTimestamp  string
	GPSLat           *float64 // nil → NULL; not 0.0, which is a valid coordinate
	GPSLon           *float64
	Status           string // defaults to "raw" if empty (see InsertPhoto)
	// QuickHash is hasher.QuickHash of the file — size plus first and last
	// 64 KiB — for the instant "what's new on this card" preview. "" → NULL.
	QuickHash string
}

// Open returns a *sql.DB pointed at path. WAL mode and a 2 s busy_timeout are
// applied immediately on every connection so concurrent readers never block the
// writer for more than that window (FL-004). When readOnly is true the
// connection uses SQLite's immutable=1 + mode=ro query parameters, which cause
// the driver itself to reject any write attempt — this is what lets the Swift
// frontend hold a safe read-only handle (FL-403).
func Open(path string, readOnly bool) (*sql.DB, error) {
	var dsn string
	if readOnly {
		dsn = fmt.Sprintf("file:%s?mode=ro&immutable=1&_busy_timeout=2000", path)
	} else {
		dsn = fmt.Sprintf("file:%s?_journal_mode=WAL&_busy_timeout=2000", path)
	}

	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, err
	}

	// Verify the connection is actually live and pragmas applied.
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}

	// WAL mode must be re-applied after every new connection on the write path
	// because the query-parameter form only works on the first connection to
	// some driver versions. Belt-and-suspenders.
	if !readOnly {
		if _, err := db.Exec("PRAGMA journal_mode=WAL;"); err != nil {
			db.Close()
			return nil, err
		}
		if _, err := db.Exec("PRAGMA busy_timeout=2000;"); err != nil {
			db.Close()
			return nil, err
		}
	}

	// Limit the pool to one writer connection so SQLite's single-writer model
	// is never violated within the process. Readers can share freely.
	if !readOnly {
		db.SetMaxOpenConns(1)
	}
	db.SetConnMaxLifetime(0)
	db.SetConnMaxIdleTime(time.Minute)

	return db, nil
}

// InitDB creates the photos table if it does not exist, using the exact schema
// from PROTOCOL.md §1. Safe to call on every startup — CREATE TABLE IF NOT
// EXISTS is idempotent.
func InitDB(db *sql.DB) error {
	const schema = `
CREATE TABLE IF NOT EXISTS photos (
    hash              TEXT PRIMARY KEY,
    original_filename TEXT,
    imported_path     TEXT,
    camera_model      TEXT,
    capture_date      TEXT,
    import_timestamp  TEXT,
    gps_lat           REAL,
    gps_lon           REAL,
    status            TEXT DEFAULT 'raw'
);

CREATE TABLE IF NOT EXISTS card_reports (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    volume_name      TEXT,
    volume_uuid      TEXT,
    started_at       TEXT,
    finished_at      TEXT,
    files_total      INTEGER,
    bytes_total      INTEGER,
    files_verified   INTEGER,
    files_problem    INTEGER,
    files_ignored    INTEGER,
    files_new        INTEGER,
    files_existing   INTEGER,
    file_types       TEXT,
    camera_models    TEXT,
    capture_first    TEXT,
    capture_last     TEXT,
    backup_state     TEXT,
    safe_to_format   INTEGER,
    problems         TEXT,
    report_path      TEXT
);

CREATE TABLE IF NOT EXISTS card_report_files (
    report_id     INTEGER REFERENCES card_reports(id),
    card_path     TEXT,
    size          INTEGER,
    hash          TEXT,
    library_path  TEXT,
    backup_path   TEXT,
    state         TEXT,
    detail        TEXT
);

CREATE TABLE IF NOT EXISTS backup_runs (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    started_at    TEXT,
    finished_at   TEXT,
    destination   TEXT,
    outcome       TEXT,
    files_copied  INTEGER,
    files_failed  INTEGER,
    error         TEXT
);

CREATE TABLE IF NOT EXISTS copy_checks (
    hash        TEXT,
    place       TEXT,
    checked_at  TEXT,
    state       TEXT,
    due         INTEGER DEFAULT 0,
    PRIMARY KEY (hash, place)
);

CREATE TABLE IF NOT EXISTS uploads (
    sha256         TEXT PRIMARY KEY,
    friendly_name  TEXT,
    uploaded_at    TEXT
);`
	if _, err := db.Exec(schema); err != nil {
		return err
	}
	// Columns added after a table first shipped. CREATE TABLE IF NOT EXISTS
	// leaves an existing table alone, so older catalogs get them here.
	if err := ensureColumn(db, "photos", "quick_hash", "TEXT"); err != nil {
		return err
	}
	if err := ensureColumn(db, "backup_runs", "files_kept", "INTEGER"); err != nil {
		return err
	}
	if err := ensureColumn(db, "backup_runs", "catalog_error", "TEXT"); err != nil {
		return err
	}
	if err := ensureColumn(db, "card_reports", "files_ignored", "INTEGER"); err != nil {
		return err
	}
	if err := ensureColumn(db, "card_reports", "files_reused", "INTEGER"); err != nil {
		return err
	}
	_, err := db.Exec("CREATE INDEX IF NOT EXISTS idx_photos_quick_hash ON photos(quick_hash)")
	return err
}

// ensureColumn adds column to table unless it already exists. Idempotent.
func ensureColumn(db *sql.DB, table, column, typ string) error {
	rows, err := db.Query("SELECT name FROM pragma_table_info(?)", table)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		if name == column {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	_, err = db.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, column, typ))
	return err
}

// QuickHashExists reports whether any photo has this quick fingerprint
// (hasher.QuickHash). Used by the card preview to tell new files from ones
// already imported without reading whole files.
func QuickHashExists(db *sql.DB, quickHash string) (bool, error) {
	var n int
	err := db.QueryRow("SELECT COUNT(1) FROM photos WHERE quick_hash = ?", quickHash).Scan(&n)
	return n > 0, err
}

// PhotoWithoutQuickHash is a row the quick-fingerprint backfill still has to fill in.
type PhotoWithoutQuickHash struct {
	Hash         string
	ImportedPath string
}

// PhotosWithoutQuickHash returns up to limit rows whose quick_hash is NULL
// (imported before quick fingerprints existed).
func PhotosWithoutQuickHash(db *sql.DB, limit int) ([]PhotoWithoutQuickHash, error) {
	rows, err := db.Query(
		"SELECT hash, imported_path FROM photos WHERE quick_hash IS NULL LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PhotoWithoutQuickHash
	for rows.Next() {
		var r PhotoWithoutQuickHash
		var p sql.NullString
		if err := rows.Scan(&r.Hash, &p); err != nil {
			return nil, err
		}
		r.ImportedPath = p.String
		out = append(out, r)
	}
	return out, rows.Err()
}

// SetQuickHash records the quick fingerprint for the row with this hash.
// An empty quickHash stores "" (not NULL) — "tried, unreadable" — so the
// backfill does not pick the row up again.
func SetQuickHash(db *sql.DB, hash, quickHash string) error {
	_, err := db.Exec("UPDATE photos SET quick_hash = ? WHERE hash = ?", quickHash, hash)
	return err
}

// LibraryEntry is the subset of a photos row card verification needs.
type LibraryEntry struct {
	ImportedPath    string
	ImportTimestamp string
	CaptureDate     string
	CameraModel     string
	QuickHash       string // "" when not yet computed (older rows)
}

// LibraryEntryByHash returns where (and when) the bytes with this hash were
// imported, and whether a row exists at all. Used by card verification to
// find a card file's copy in originals/.
func LibraryEntryByHash(db *sql.DB, hash string) (LibraryEntry, bool, error) {
	var p, ts, cd, cm, qh sql.NullString
	err := db.QueryRow(`
SELECT imported_path, import_timestamp, capture_date, camera_model, quick_hash
FROM photos WHERE hash = ?`, hash).Scan(&p, &ts, &cd, &cm, &qh)
	if err == sql.ErrNoRows {
		return LibraryEntry{}, false, nil
	}
	if err != nil {
		return LibraryEntry{}, false, err
	}
	return LibraryEntry{ImportedPath: p.String, ImportTimestamp: ts.String,
		CaptureDate: cd.String, CameraModel: cm.String, QuickHash: qh.String}, true, nil
}

// LastVerifiedFiles returns, for the card with this volume UUID, every card
// path whose most recent check ended "verified", keyed by card_path. A path
// whose latest row is any other state is left out, so a file that last
// failed is always checked in full again. Empty UUID → empty map (a card
// that can't be identified never reuses anything).
func LastVerifiedFiles(db *sql.DB, volumeUUID string) (map[string]CardReportFile, error) {
	out := make(map[string]CardReportFile)
	if volumeUUID == "" {
		return out, nil
	}
	rows, err := db.Query(`
SELECT f.card_path, f.size, f.hash, f.library_path, f.backup_path, f.state, r.started_at
FROM card_report_files f JOIN card_reports r ON r.id = f.report_id
WHERE r.volume_uuid = ?
ORDER BY f.report_id`, volumeUUID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	latest := make(map[string]CardReportFile)
	for rows.Next() {
		var f CardReportFile
		var size sql.NullInt64
		var hash, lib, bak, state, at sql.NullString
		if err := rows.Scan(&f.CardPath, &size, &hash, &lib, &bak, &state, &at); err != nil {
			return nil, err
		}
		f.Size, f.Hash, f.LibraryPath, f.BackupPath, f.State, f.CheckedAt =
			size.Int64, hash.String, lib.String, bak.String, state.String, at.String
		latest[f.CardPath] = f // later reports overwrite earlier ones
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for k, f := range latest {
		if f.State == "verified" && f.Hash != "" {
			out[k] = f
		}
	}
	return out, nil
}

// CardReport mirrors one card_reports row: the outcome of one end-to-end
// verification of an SD card (PROTOCOL.md §1). Problems is a list of
// human-readable sentences; it is stored newline-joined.
type CardReport struct {
	ID            int64
	VolumeName    string
	VolumeUUID    string
	StartedAt     string // RFC 3339, UTC
	FinishedAt    string
	FilesTotal    int
	BytesTotal    int64
	FilesVerified int
	FilesProblem  int
	FilesIgnored  int // known types switched off in File Types; never block
	// FilesNew counts verified files imported during this card session;
	// FilesExisting counts ones already in the library from an earlier
	// import (same card re-inserted, or a file shot on two cards).
	FilesNew      int
	FilesExisting int
	// FilesReused counts verified files an incremental check confirmed by
	// size and fingerprint (unchanged since the last check of this card)
	// instead of re-reading them; 0 for a full check.
	FilesReused  int
	FileTypes    string // e.g. "ARW 312 · JPG 312 · MP4 4"
	CameraModels string // comma-separated, e.g. "ILCE-7CM2"
	CaptureFirst string // exiftool layout "2006:01:02 15:04:05", "" if unknown
	CaptureLast  string
	BackupState  string
	SafeToFormat bool
	Problems     []string
	ReportPath   string
}

// CardReportFile mirrors one card_report_files row: the verdict for one file
// on the card.
type CardReportFile struct {
	// CheckedAt is when the check that produced this row started (RFC
	// 3339). Filled only by LastVerifiedFiles; not stored per file.
	CheckedAt   string
	CardPath    string
	Size        int64
	Hash        string
	LibraryPath string
	BackupPath  string
	State       string
	Detail      string
}

// InsertCardReport writes a report and its per-file rows in one transaction
// and returns the new report id.
func InsertCardReport(db *sql.DB, r CardReport, files []CardReportFile) (int64, error) {
	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback() //nolint:errcheck — no-op after Commit

	res, err := tx.Exec(`
INSERT INTO card_reports
    (volume_name, volume_uuid, started_at, finished_at, files_total, bytes_total,
     files_verified, files_problem, files_ignored, files_new, files_existing, files_reused,
     file_types, camera_models, capture_first, capture_last, backup_state, safe_to_format,
     problems, report_path)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.VolumeName, r.VolumeUUID, r.StartedAt, r.FinishedAt, r.FilesTotal, r.BytesTotal,
		r.FilesVerified, r.FilesProblem, r.FilesIgnored, r.FilesNew, r.FilesExisting, r.FilesReused, r.FileTypes,
		r.CameraModels, r.CaptureFirst, r.CaptureLast, r.BackupState, r.SafeToFormat,
		strings.Join(r.Problems, "\n"), r.ReportPath)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}

	stmt, err := tx.Prepare(`
INSERT INTO card_report_files
    (report_id, card_path, size, hash, library_path, backup_path, state, detail)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	for _, f := range files {
		if _, err := stmt.Exec(id, f.CardPath, f.Size, f.Hash, f.LibraryPath,
			f.BackupPath, f.State, f.Detail); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

// LastCardReport returns the most recent card report, or nil when no card
// has ever been verified.
func LastCardReport(db *sql.DB) (*CardReport, error) {
	reps, err := RecentCardReports(db, 1)
	if err != nil || len(reps) == 0 {
		return nil, err
	}
	return &reps[0], nil
}

// RecentCardReports returns up to n card reports, newest first.
func RecentCardReports(db *sql.DB, n int) ([]CardReport, error) {
	return queryCardReports(db, "ORDER BY id DESC LIMIT ?", n)
}

// CardReportByID returns one card report with its per-file rows in the order
// they were checked, or a nil report when id does not exist.
func CardReportByID(db *sql.DB, id int64) (*CardReport, []CardReportFile, error) {
	reps, err := queryCardReports(db, "WHERE id = ?", id)
	if err != nil || len(reps) == 0 {
		return nil, nil, err
	}
	rows, err := db.Query(`
SELECT card_path, size, hash, library_path, backup_path, state, detail
FROM card_report_files WHERE report_id = ? ORDER BY rowid`, id)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var files []CardReportFile
	for rows.Next() {
		var size sql.NullInt64
		var path, hash, lib, bak, state, detail sql.NullString
		if err := rows.Scan(&path, &size, &hash, &lib, &bak, &state, &detail); err != nil {
			return nil, nil, err
		}
		files = append(files, CardReportFile{CardPath: path.String, Size: size.Int64, Hash: hash.String,
			LibraryPath: lib.String, BackupPath: bak.String, State: state.String, Detail: detail.String})
	}
	return &reps[0], files, rows.Err()
}

// queryCardReports runs the card_reports SELECT with the given tail clause.
func queryCardReports(db *sql.DB, tail string, arg any) ([]CardReport, error) {
	rows, err := db.Query(`
SELECT id, volume_name, volume_uuid, started_at, finished_at, files_total, bytes_total,
       files_verified, files_problem, COALESCE(files_ignored, 0), files_new, files_existing,
       COALESCE(files_reused, 0), file_types, camera_models, capture_first, capture_last,
       backup_state, safe_to_format, problems, report_path
FROM card_reports `+tail, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CardReport
	for rows.Next() {
		var r CardReport
		var problems, reportPath sql.NullString
		if err := rows.Scan(
			&r.ID, &r.VolumeName, &r.VolumeUUID, &r.StartedAt, &r.FinishedAt, &r.FilesTotal,
			&r.BytesTotal, &r.FilesVerified, &r.FilesProblem, &r.FilesIgnored, &r.FilesNew, &r.FilesExisting,
			&r.FilesReused, &r.FileTypes, &r.CameraModels, &r.CaptureFirst, &r.CaptureLast,
			&r.BackupState, &r.SafeToFormat, &problems, &reportPath); err != nil {
			return nil, err
		}
		if problems.String != "" {
			r.Problems = strings.Split(problems.String, "\n")
		}
		r.ReportPath = reportPath.String
		out = append(out, r)
	}
	return out, rows.Err()
}

// Backup run outcomes (backup_runs.outcome) — closed set, PROTOCOL.md §1.
const (
	BackupOK            = "ok"
	BackupFailed        = "failed"
	BackupDriveMissing  = "drive_missing"
	BackupRcloneMissing = "rclone_missing"
)

// BackupRun mirrors one backup_runs row.
type BackupRun struct {
	ID          int64
	StartedAt   string // RFC 3339, UTC
	FinishedAt  string
	Destination string
	Outcome     string
	FilesCopied int
	FilesFailed int
	// FilesKept counts library files that changed after they were backed
	// up; the backup kept the earlier (camera) version. Not a failure.
	FilesKept int
	Error     string // human-readable (rclonerun.Explain), "" on success
	// CatalogError says why the catalog snapshot after this backup failed, ""
	// if it didn't. Only on the run RunBackup returns: the row is inserted
	// before the snapshot, and SetCatalogError fills it in after.
	CatalogError string
}

// InsertBackupRun records one backup attempt.
func InsertBackupRun(db *sql.DB, r BackupRun) error {
	_, err := db.Exec(`
INSERT INTO backup_runs
    (started_at, finished_at, destination, outcome, files_copied, files_failed, files_kept, error)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		r.StartedAt, r.FinishedAt, r.Destination, r.Outcome, r.FilesCopied, r.FilesFailed, r.FilesKept, r.Error)
	return err
}

// SetCatalogError records on the newest backup_runs row how its catalog
// snapshot went: a plain sentence, or "" if it was saved. A row that never gets
// this (no drive, or the daemon was killed first) keeps NULL: not tried.
func SetCatalogError(db *sql.DB, msg string) error {
	_, err := db.Exec(
		"UPDATE backup_runs SET catalog_error = ? WHERE id = (SELECT MAX(id) FROM backup_runs)", msg)
	return err
}

// LastCatalogError returns how the most recent catalog snapshot tried on
// destination went: "" if it was saved or none was ever tried there. Runs that
// tried none are skipped, so unplugging the drive doesn't clear a failure.
func LastCatalogError(db *sql.DB, destination string) (string, error) {
	var msg string
	err := db.QueryRow(`
SELECT catalog_error FROM backup_runs
WHERE catalog_error IS NOT NULL AND destination = ? ORDER BY id DESC LIMIT 1`, destination).Scan(&msg)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return msg, err
}

// LastBackupRun returns the most recent backup attempt, or nil if none.
func LastBackupRun(db *sql.DB) (*BackupRun, error) {
	return scanBackupRun(db.QueryRow(`
SELECT id, started_at, finished_at, destination, outcome, files_copied, files_failed,
       COALESCE(files_kept, 0), error
FROM backup_runs ORDER BY id DESC LIMIT 1`))
}

// LastSuccessfulBackupAt returns finished_at of the most recent successful
// backup, or "" if there has never been one.
func LastSuccessfulBackupAt(db *sql.DB) (string, error) {
	var ts sql.NullString
	err := db.QueryRow(
		"SELECT MAX(finished_at) FROM backup_runs WHERE outcome = ?", BackupOK).Scan(&ts)
	return ts.String, err
}

func scanBackupRun(row *sql.Row) (*BackupRun, error) {
	var r BackupRun
	var errText sql.NullString
	err := row.Scan(&r.ID, &r.StartedAt, &r.FinishedAt, &r.Destination, &r.Outcome,
		&r.FilesCopied, &r.FilesFailed, &r.FilesKept, &errText)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.Error = errText.String
	return &r, nil
}

// HashExists reports whether a row with the given hash already exists. Used by
// ingest (FL-201) to skip duplicates without re-hashing the full file.
func HashExists(db *sql.DB, hash string) (bool, error) {
	var n int
	err := db.QueryRow("SELECT COUNT(1) FROM photos WHERE hash = ?", hash).Scan(&n)
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// InsertPhoto adds a new row to the photos table. If p.Status is empty it is
// set to "raw" (the PROTOCOL.md §1 default; belt-and-suspenders over the SQL
// DEFAULT so callers don't need to think about it).
func InsertPhoto(db *sql.DB, p Photo) error {
	if p.Status == "" {
		p.Status = "raw"
	}
	_, err := db.Exec(`
INSERT INTO photos
    (hash, original_filename, imported_path, camera_model, capture_date,
     import_timestamp, gps_lat, gps_lon, status, quick_hash)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.Hash, p.OriginalFilename, p.ImportedPath, p.CameraModel,
		p.CaptureDate, p.ImportTimestamp, p.GPSLat, p.GPSLon, p.Status,
		sql.NullString{String: p.QuickHash, Valid: p.QuickHash != ""},
	)
	return err
}

// TakePhotos deletes the rows whose imported_path is one of paths, all or none,
// and returns them so InsertPhoto can put back any whose file stayed.
func TakePhotos(db *sql.DB, paths []string) ([]Photo, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck — no-op after Commit
	var out []Photo
	for _, path := range paths {
		rows, err := tx.Query(`
DELETE FROM photos WHERE imported_path = ?
RETURNING hash, COALESCE(original_filename, ''), imported_path, camera_model, COALESCE(capture_date, ''),
          COALESCE(import_timestamp, ''), gps_lat, gps_lon, COALESCE(status, ''), COALESCE(quick_hash, '')`, path)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var p Photo
			if err := rows.Scan(&p.Hash, &p.OriginalFilename, &p.ImportedPath, &p.CameraModel, &p.CaptureDate,
				&p.ImportTimestamp, &p.GPSLat, &p.GPSLon, &p.Status, &p.QuickHash); err != nil {
				rows.Close()
				return nil, err
			}
			out = append(out, p)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	// Were it imported again, an old result would be about a file that is gone.
	for _, p := range out {
		if _, err := tx.Exec("DELETE FROM copy_checks WHERE hash = ?", p.Hash); err != nil {
			return nil, err
		}
	}
	return out, tx.Commit()
}

// Status values are the closed set defined in PROTOCOL.md §1. Use these
// constants instead of bare strings so a typo is a compile error, not a
// silent wrong-status write.
const (
	StatusRaw       = "raw"
	StatusEdited    = "edited"
	StatusPublished = "published"
)

// UpdateStatusByHashPrefix sets status on the row whose hash starts with
// hashPrefix (the 8-char prefix embedded in outgest filenames). Returns true
// when a row was matched and updated, false when no row matched — a false
// return is not an error (the file may have been imported before the DB
// existed, or the name may not correspond to any tracked photo).
// Call site: outgest → StatusPublished (FL-202).
func UpdateStatusByHashPrefix(db *sql.DB, hashPrefix, status string) (bool, error) {
	res, err := db.Exec("UPDATE photos SET status = ? WHERE hash LIKE ?",
		status, hashPrefix+"%")
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// PhotoCount returns the total number of rows in the photos table. Used by the
// status handler (FL-302) and the Swift status display (FL-403).
func PhotoCount(db *sql.DB) (int, error) {
	var n int
	err := db.QueryRow("SELECT COUNT(1) FROM photos").Scan(&n)
	return n, err
}

// LastImport returns the maximum import_timestamp across all rows, or an empty
// string if the table is empty. Used by the status handler (FL-302) and the
// Swift polling loop (FL-403/FL-405) to detect whether a new ingest occurred.
func LastImport(db *sql.DB) (string, error) {
	var ts sql.NullString
	err := db.QueryRow("SELECT MAX(import_timestamp) FROM photos").Scan(&ts)
	if err != nil {
		return "", err
	}
	return ts.String, nil
}
