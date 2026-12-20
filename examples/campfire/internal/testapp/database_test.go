package testapp

import "testing"

func TestDatabase(t *testing.T) {
	t.Chdir(t.TempDir())
	first := Database(t)
	if _, err := first.ExecContext(t.Context(), "INSERT INTO accounts(id, name) VALUES (1, 'First')"); err != nil {
		t.Fatal(err)
	}
	second := Database(t)
	var n int
	if err := second.QueryRowContext(t.Context(), "SELECT count(*) FROM accounts").Scan(&n); err != nil || n != 0 {
		t.Fatalf("second database had %d accounts, want none, error %v", n, err)
	}
	var name string
	if err := first.QueryRowContext(t.Context(), "SELECT name FROM accounts WHERE id=1").Scan(&name); err != nil || name != "First" {
		t.Fatalf("first account %q, error %v", name, err)
	}
}
