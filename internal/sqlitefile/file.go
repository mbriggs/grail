// Package sqlitefile opens literal filesystem paths with the application's
// registered "sqlite" driver. Never interpret a filename as a driver DSN.
package sqlitefile

import (
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
)

// DefaultPath keeps environments separate when no database file was specified.
func DefaultPath(env string) (string, error) {
	if env == "" {
		env = "development"
	}
	if !filepath.IsLocal(env) || filepath.Base(env) != env || env == "." {
		return "", errors.New("set GRAIL_SQLITE_PATH when GRAIL_ENV is not a directory name")
	}
	return filepath.Join("db", env+".sqlite3"), nil
}

// Open gives schema readers the application busy timeout for WAL recovery.
// Migration writers may create the database and fail fast on contention.
func Open(path string, readOnly bool) (*sql.DB, error) {
	if readOnly {
		return OpenExisting(path, true)
	}
	if path == "" {
		return nil, errors.New("sqlite: empty database path")
	}
	//nolint:gosec // The database path is application configuration. O_EXCL prevents replacing an existing file.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	if err == nil {
		if err := f.Close(); err != nil {
			return nil, err
		}
	}
	return open(path, url.Values{"mode": {"rw"}})
}

// OpenExisting waits for short-lived application locks without creating a
// missing database or changing its journal mode.
func OpenExisting(path string, readOnly bool) (*sql.DB, error) {
	return open(path, existingOptions(readOnly))
}

func existingOptions(readOnly bool) url.Values {
	options := url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(5000)"}}
	if !readOnly {
		options.Set("mode", "rw")
		options.Add("_pragma", "foreign_keys(1)")
		options.Set("_txlock", "immediate")
	}
	return options
}

func open(path string, options url.Values) (*sql.DB, error) {
	dsn, err := fileURI(path, options)
	if err != nil {
		return nil, err
	}
	return sql.Open("sqlite", dsn)
}

// ApplicationDSN applies the same writer settings on every physical
// connection. Test pools keep SQLite's own automatic checkpoints.
func ApplicationDSN(path string, background bool) (string, error) {
	options := existingOptions(false)
	options.Add("_pragma", "journal_mode(WAL)")
	options.Add("_pragma", "journal_size_limit(67108864)")
	if background {
		options.Add("_pragma", "wal_autocheckpoint(0)")
	}
	return fileURI(path, options)
}

func fileURI(path string, options url.Values) (string, error) {
	if path == "" {
		return "", errors.New("sqlite: empty database path")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	uri := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: options.Encode()}
	return uri.String(), nil
}
