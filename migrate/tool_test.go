//go:build !grail_sqlite

package migrate

import (
	"errors"
	"testing"
)

func TestToolURL(t *testing.T) {
	const base = "postgresql://user@localhost/shop"
	const options = "options=-c%20a.b%3D1&application_name=A+B%20C&host=%2Ftmp"
	for _, test := range []struct {
		raw, want, password string
		set                 bool
	}{
		{base, base, "", false},
		{base + "?statement_cache_capacity=0&default_query_exec_mode=exec&pool_max_conns=4&sslmode=require", base + "?sslmode=require", "", false},
		{"postgresql://user:a+b%3Ac@localhost/shop", base, "a+b:c", true},
		{base + "?password=x&" + options + "&%70assword=%20a+b%2Bc%20", base + "?" + options, " a+b+c ", true},
		{base + "?password=", base, "", true},
	} {
		got, password, set, err := toolURL(test.raw)
		if err != nil || got != test.want || password != test.password || set != test.set {
			t.Errorf("%q: got %q, %q, %t, %v", test.raw, got, password, set, err)
		}
	}
}

func TestToolDiagnostics(t *testing.T) {
	t.Parallel()
	cause := errors.New("exit status 1")
	for _, tc := range []struct{ name, detail, want string }{
		{"pg_dump", "pg_dump: error: aborting because of server version mismatch", "pg_dump: server version mismatch"},
		{"pg_dump", "pg_dump: error: query failed: ERROR: permission denied for table", "pg_dump: permission denied"},
		{"psql", "psql: error: connection to server at host failed", "psql: connection to server"},
		{"psql", "psql: error: schema.sql: No such file or directory", "psql: No such file or directory"},
		{"pg_dump", "unrecognized", "pg_dump"},
	} {
		err := toolError(tc.name, []byte(tc.detail+" postgres://user:secret@host/app"), cause)
		if err.Error() != tc.want+": exit status 1" || !errors.Is(err, cause) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}
