package sqlitefile

import (
	_ "modernc.org/sqlite"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLiteralDatabasePath(t *testing.T) {
	dsn, err := ApplicationDSN("file#1%2f.sqlite", false)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(dsn)
	if err != nil || u.Fragment != "" || !strings.HasSuffix(u.Path, "file#1%2f.sqlite") {
		t.Fatal(dsn, err)
	}
}

func TestCreationPermissionsAndEmptyPath(t *testing.T) {
	if _, err := Open("", false); err == nil {
		t.Fatal("accepted empty path")
	}
	if _, err := ApplicationDSN("", false); err == nil {
		t.Fatal("accepted empty DSN path")
	}
	path := filepath.Join(t.TempDir(), "private.db")
	db, err := Open(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	if err = db.PingContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0077 != 0 {
		t.Fatal(info.Mode())
	}
}
