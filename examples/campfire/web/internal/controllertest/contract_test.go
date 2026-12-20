package controllertest

import (
	"testing"
)

func TestControllerIsolation(t *testing.T) {
	a, b := New(t), New(t)
	if _, err := a.DB.ExecContext(t.Context(), "CREATE TABLE marker(id INTEGER)"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := b.DB.QueryRowContext(t.Context(), "SELECT count(*) FROM sqlite_schema WHERE name='marker'").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
