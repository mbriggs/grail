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
	dsn, err := fileURI(path, url.Values{"mode": {mode}})
	if err != nil {
		return nil, err
	}
	return sql.Open("sqlite", dsn)
}

// ApplicationDSN applies the same writer settings on every physical
// connection. Test pools keep SQLite's own automatic checkpoints.
func ApplicationDSN(path string, background bool) (string, error) {
	options := url.Values{
		"mode":    {"rw"},
		"_pragma": {"busy_timeout(5000)", "foreign_keys(1)", "journal_mode(WAL)", "journal_size_limit(67108864)"},
		"_txlock": {"immediate"},
	}
	if background {
		options.Add("_pragma", "wal_autocheckpoint(0)")
	}
	return fileURI(path, options)
}

func fileURI(path string, options url.Values) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	uri := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: options.Encode()}
	return uri.String(), nil
}
