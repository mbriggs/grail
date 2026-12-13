// Package sqlitefile opens literal filesystem paths with the application's
// registered "sqlite" driver. Never interpret a filename as a driver DSN.
package sqlitefile

import (
	"database/sql"
	"net/url"
	"path/filepath"
)

func Open(path string, readOnly bool) (*sql.DB, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path)}
	if readOnly {
		u.RawQuery = "mode=ro"
	}
	return sql.Open("sqlite", u.String())
}
