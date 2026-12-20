//go:build !grail_sqlite

package migrate

import (
	"testing"
	"testing/fstest"
)

func TestEmptyRunnerRejectsAmbientDatabase(t *testing.T) {
	t.Setenv("PGHOST", "invalid.invalid")
	if _, err := (Runner{}).Status(t.Context()); err == nil || err.Error() != "missing database URL or SQLitePath" {
		t.Fatalf("Status: %v", err)
	}
	if err := (Runner{}).Migrate(t.Context()); err == nil || err.Error() != "missing database URL" {
		t.Fatalf("Migrate: %v", err)
	}
}

func TestApplicationCheckUsesEmbeddedSources(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := checkApplication(fstest.MapFS{"1_init.sql": {Data: []byte("SELECT 1")}}, map[Version]bool{1: true}); err != nil {
		t.Fatal(err)
	}
}

func TestRunnerRejectsBothDatabases(t *testing.T) {
	r := Runner{URL: "postgres://invalid.invalid/app", SQLitePath: t.TempDir() + "/app.sqlite"}
	for name, run := range map[string]func() error{
		"status":     func() error { _, err := r.Status(t.Context()); return err },
		"migrate":    func() error { return r.Migrate(t.Context()) },
		"seed":       func() error { return r.Seed(t.Context(), "SELECT 1") },
		"initialize": func() error { return r.Initialize(t.Context()) },
		"dump":       func() error { return r.Dump(t.Context(), "unused.sql") },
		"refresh":    func() error { _, err := r.RefreshSnapshot(t.Context(), "unused.sql"); return err },
		"load":       func() error { return r.Load(t.Context(), "missing.sql") },
	} {
		t.Run(name, func(t *testing.T) {
			if err := run(); err == nil || err.Error() != "choose either URL or SQLitePath" {
				t.Fatalf("%v", err)
			}
		})
	}
}
