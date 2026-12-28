package db

import (
	"database/sql"
	"errors"
)

// RecordUpload remembers that the export with this content was uploaded
// (PROTOCOL.md §16).
func RecordUpload(db *sql.DB, sha256, friendlyName, uploadedAt string) error {
	_, err := db.Exec(
		`INSERT OR REPLACE INTO uploads (sha256, friendly_name, uploaded_at) VALUES (?, ?, ?)`,
		sha256, friendlyName, uploadedAt)
	return err
}

// Uploaded reports whether this exact content was uploaded before.
func Uploaded(db *sql.DB, sha256 string) (bool, error) {
	var n int
	err := db.QueryRow(`SELECT COUNT(*) FROM uploads WHERE sha256 = ?`, sha256).Scan(&n)
	return n > 0, err
}

// CaptureByHashPrefix returns the capture date and camera of the library photo
// whose hash starts with prefix; both are "" when there is none.
func CaptureByHashPrefix(db *sql.DB, prefix string) (captureDate, camera string, err error) {
	err = db.QueryRow(
		`SELECT COALESCE(capture_date, ''), COALESCE(camera_model, '') FROM photos WHERE hash LIKE ? || '%' LIMIT 1`,
		prefix).Scan(&captureDate, &camera)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	return captureDate, camera, err
}
