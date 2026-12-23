package store

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/Yata-Dash/Yata-Dash/internal/fsperm"
)

// LastVersion returns the Yata version that last ran on the database at path,
// without opening it as a DB, which would convert it. "" means there is no
// database, or it was last run by a version that didn't record this.
func LastVersion(path string) (string, error) {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return "", nil // opening it would create it
	}
	h, err := openRaw(path)
	if err != nil {
		return "", err
	}
	defer h.Close()
	var tables int
	if err := h.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'app_info'`).Scan(&tables); err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	if tables == 0 {
		return "", nil
	}
	var v string
	err = h.QueryRow(`SELECT value FROM app_info WHERE key = 'version'`).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// SetVersion records the version now running on the database.
func (d *DB) SetVersion(v string) error {
	_, err := d.sql.Exec(`INSERT INTO app_info (key, value) VALUES ('version', ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, v)
	return err
}

// Snapshot writes the database at path to the new file dst, whole: what is
// still in the write-ahead log is in it too, so dst needs no other file.
func Snapshot(path, dst string) error {
	h, err := openRaw(path)
	if err != nil {
		return err
	}
	defer h.Close()
	if _, err := h.Exec(`VACUUM INTO ?`, dst); err != nil {
		return fmt.Errorf("copy %s: %w", path, err)
	}
	return fsperm.File(dst)
}

// openRaw opens a database as it is, converting nothing.
func openRaw(path string) (*sql.DB, error) {
	return sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
}
