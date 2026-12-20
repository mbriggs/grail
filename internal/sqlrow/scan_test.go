package sqlrow

import (
	"database/sql"
	_ "modernc.org/sqlite"
	"testing"
)

func TestManagedScanRejectsRawBytes(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	managed := struct{ Queryer }{db}
	var raw sql.RawBytes
	if err := Scan(t.Context(), managed, "SELECT 'hello'", nil, &raw); err == nil {
		t.Fatal("accepted RawBytes with expired lifetime")
	}
	var value string
	if err := Scan(t.Context(), managed, "SELECT 'hello'", nil, &value); err != nil || value != "hello" {
		t.Fatal(value, err)
	}
}
