package main

import (
	"context"
	"testing"

	"github.com/mbriggs/grail/migrate"
)

func TestDatabaseURLParseErrorsHideCredentials(t *testing.T) {
	raw := "postgres://user:private-password@localhost:invalid/database"
	c := cli{}
	checks := []func() error{
		func() error { return c.database(context.Background(), migrate.Runner{URL: raw}, "db:create") },
		func() error { _, err := inspect(context.Background(), raw, "public"); return err },
		func() error { return c.records(context.Background(), raw, false) },
	}
	for _, check := range checks {
		if err := check(); err == nil || err.Error() != "invalid DATABASE_URL" {
			t.Fatalf("unexpected parse error: %v", err)
		}
	}
	if _, err := parseDatabaseConfig("postgres://localhost/database"); err != nil {
		t.Fatal(err)
	}
}
