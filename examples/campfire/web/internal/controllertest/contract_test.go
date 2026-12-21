package controllertest

import (
	"testing"

	"github.com/mbriggs/grail/record"
)

func TestControllerIsolation(t *testing.T) {
	a, b := New(t), New(t)
	if _, err := a.DB.Exec(t.Context(), "CREATE TABLE marker(id INTEGER)"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := record.ScanRow(t.Context(), b.DB, "SELECT count(*) FROM sqlite_schema WHERE name='marker'", nil, &n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
