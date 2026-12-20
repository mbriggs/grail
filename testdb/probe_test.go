//go:build !grail_sqlite

package testdb

import "testing"

func TestReadProbeRejectsNonReads(t *testing.T) {
	var p postgresProbe
	if _, err := p.Exec(t.Context(), "DELETE FROM items"); err == nil {
		t.Fatal("accepted write")
	}
	if _, err := p.Begin(t.Context()); err == nil || p.calls != 2 {
		t.Fatal("accepted transaction", p.calls)
	}
}
