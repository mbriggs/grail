// Package sqlitefile opens literal filesystem paths with the application's
// registered "sqlite" driver. Never interpret a filename as a driver DSN.
package sqlitefile

import (
	"database/sql"
	"net/url"
	"path/filepath"
)

func Open(path string, readOnly bool) (*sql.DB, error) {
	if readOnly {
		return open(path, "ro")
	}
	return open(path, "rwc")
}

// OpenExisting permits writes but never creates a missing database.
func OpenExisting(path string) (*sql.DB, error) {
	return open(path, "rw")
}

func open(path, mode string) (*sql.DB, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path)}
	u.RawQuery = "mode=" + mode
	return sql.Open("sqlite", u.String())
}
