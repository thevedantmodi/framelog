package db

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// Catalog snapshots (PROTOCOL.md §13). The SQLite side lives here so nothing
// outside this package needs to know the driver; core/backup decides where
// snapshots go and how many are kept.

// FilePath returns the file behind an open catalog handle, so a snapshot is
// always taken of the database actually in use.
func FilePath(conn *sql.DB) (string, error) {
	var path string
	if err := conn.QueryRow("SELECT file FROM pragma_database_list WHERE name = 'main'").Scan(&path); err != nil {
		return "", err
	}
	if path == "" {
		return "", errors.New("database has no file (in-memory)")
	}
	return path, nil
}

// Snapshot writes a consistent copy of the live catalog at src to dst, which
// must not exist yet, and checks the copy's integrity. It includes changes
// still in the write-ahead log, which a plain file copy would miss.
//
// It opens its own read-only connection rather than taking the daemon's: that
// pool has a single connection, so borrowing it would block `status` (and
// every import) until the copy was done.
func Snapshot(src, dst string) error {
	conn, err := openURI(src, "mode=ro&_busy_timeout=2000")
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.Exec("VACUUM INTO ?", dst); err != nil {
		return fmt.Errorf("VACUUM INTO: %w", err)
	}
	return CheckIntegrity(dst)
}

// CheckIntegrity runs SQLite's full integrity check on a snapshot.
func CheckIntegrity(path string) error {
	conn, err := openSnapshot(path)
	if err != nil {
		return err
	}
	defer conn.Close()
	var first string
	if err := conn.QueryRow("PRAGMA integrity_check(1)").Scan(&first); err != nil {
		return fmt.Errorf("integrity check: %w", err)
	}
	if first != "ok" {
		return fmt.Errorf("integrity check: %s", first)
	}
	return nil
}

// SnapshotPhotoCount returns how many photos a snapshot lists.
func SnapshotPhotoCount(path string) (int, error) {
	conn, err := openSnapshot(path)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	return PhotoCount(conn)
}

// SnapshotDigest fingerprints a snapshot's schema and rows, so two snapshots
// can be compared for having the same content. backup_runs is left out: every
// backup adds a row there, so no two snapshots would ever be equal.
func SnapshotDigest(path string) (string, error) {
	conn, err := openSnapshot(path)
	if err != nil {
		return "", err
	}
	defer conn.Close()

	rows, err := conn.Query(`SELECT name, sql FROM sqlite_master
WHERE type = 'table' AND name NOT LIKE 'sqlite\_%' ESCAPE '\' AND name != 'backup_runs' ORDER BY name`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var tables [][2]string
	for rows.Next() {
		var t [2]string
		if err := rows.Scan(&t[0], &t[1]); err != nil {
			return "", err
		}
		tables = append(tables, t)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}

	h := sha256.New()
	for _, t := range tables {
		fmt.Fprintf(h, "table %q %q\n", t[0], t[1])
		if err := eachRow(conn, t[0], func(vals []any) {
			for _, v := range vals {
				s := fmt.Sprint(v)
				fmt.Fprintf(h, "%T %d %s\n", v, len(s), s)
			}
		}); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func eachRow(conn *sql.DB, table string, fn func([]any)) error {
	rows, err := conn.Query(`SELECT * FROM "` + strings.ReplaceAll(table, `"`, `""`) + `" ORDER BY rowid`)
	if err != nil {
		return err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return err
	}
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		fn(vals)
	}
	return rows.Err()
}

// openSnapshot opens a finished snapshot. immutable=1 keeps SQLite from
// creating -wal/-shm/-journal files next to it on the backup drive. Never use
// it on the live catalog: it ignores the write-ahead log.
func openSnapshot(path string) (*sql.DB, error) {
	return openURI(path, "mode=ro&immutable=1")
}

// openURI escapes path, since a drive can be called "Photos 100%?".
func openURI(path, query string) (*sql.DB, error) {
	conn, err := sql.Open("sqlite3", "file:"+(&url.URL{Path: path}).EscapedPath()+"?"+query)
	if err != nil {
		return nil, err
	}
	if err := conn.Ping(); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}
