package sqlitefile

import (
	"net/url"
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
