package main

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestStore(t *testing.T) {
	raw := os.Getenv("GRAIL_TEST_URL")
	if raw == "" {
		t.Skip("set GRAIL_TEST_URL to run PostgreSQL integration tests")
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"mod", "init", "example.com/store"}, {"mod", "edit", "-replace=grail=" + root, "-require=grail@v0.0.0"}} {
		if out, err := exec.CommandContext(ctx, "go", args...).CombinedOutput(); err != nil {
			t.Fatalf("store module: %s", out)
		}
	}
	grail := func(args ...string) { t.Helper(); check(run(ctx, args)) }
	admin, err := pgx.Connect(ctx, raw)
	check(err)
	t.Cleanup(func() { admin.Close(context.Background()) })
	u, err := url.Parse(raw)
	check(err)
	name := fmt.Sprintf("store_%d", time.Now().UnixNano())
	u.Path = "/" + name
	t.Setenv("DATABASE_URL", u.String())
	t.Setenv("GRAIL_ENV", "development")
	t.Setenv("GRAIL_CONFIRM_DROP", "")
	t.Cleanup(func() {
		_, err := admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+name)
		if err != nil {
			t.Error(err)
		}
	})
	grail("db:create")
	check(os.MkdirAll("db", 0755))
	original := []byte("-- snapshot awaiting prepare\n")
	check(os.WriteFile("db/schema.sql", original, 0644))
	grail("db:migrate")
	if body, err := os.ReadFile("db/schema.sql"); err != nil || !bytes.Equal(body, original) {
		t.Fatal("empty migration overwrote pending snapshot", err)
	}
	grail("g", "model", "Person", "email:string:uniq")
	grail("g", "model", "Post", "person:references", "title:string")
	grail("g", "migration", "AddPublishedToPosts", "published:boolean")
	grail("db:prepare")
	for _, path := range []string{"db/schema.sql", "domain/records.gen.go"} {
		info, err := os.Stat(path)
		check(err)
		if info.Mode().Perm() != 0644 {
			t.Errorf("%s mode %o", path, info.Mode().Perm())
		}
	}
	read := func(p string) []byte { t.Helper(); b, err := os.ReadFile(p); check(err); return b }
	records := read("domain/records.gen.go")
	for _, s := range []string{"type Person struct", "PersonID", "db:\"person_id\"", "*bool"} {
		if !strings.Contains(string(records), s) {
			t.Fatalf("missing %s in %s", s, records)
		}
	}
	if out, err := exec.CommandContext(ctx, "go", "mod", "tidy").CombinedOutput(); err != nil {
		t.Fatalf("dependencies: %s", out)
	}
	if out, err := exec.CommandContext(ctx, "go", "test", "./...").CombinedOutput(); err != nil {
		t.Fatalf("generated code: %s", out)
	}
	grail("db:generate", "--check")
	const path = "domain/records.gen.go"
	stale := append([]byte{}, records...)
	stale = append(stale, []byte("// obsolete field\n")...)
	check(os.WriteFile(path, stale, 0600))
	if run(ctx, []string{"db:generate", "--check"}) == nil || !bytes.Equal(stale, read(path)) {
		t.Fatal("stale check passed or rewrote the file")
	}
	grail("db:generate")
	if !bytes.Equal(records, read(path)) {
		t.Fatal("generation did not restore current schema")
	}
	snapshot := read("db/schema.sql")
	grail("db:migrate")
	if !bytes.Equal(snapshot, read("db/schema.sql")) {
		t.Error("unchanged schema produced a noisy diff")
	}
	for _, op := range []string{"db:drop", "db:reset", "db:migrate:reset"} {
		if run(ctx, []string{op}) == nil {
			t.Fatalf("unconfirmed %s succeeded", op)
		}
	}
	grail("db:check")
	t.Setenv("GRAIL_CONFIRM_DROP", name)
	t.Setenv("GRAIL_ENV", "test")
	if run(ctx, []string{"db:drop"}) == nil {
		t.Fatal("cross-environment drop succeeded")
	}
	t.Setenv("GRAIL_ENV", "development")
	grail("db:reset")
	grail("db:check")
	grail("db:rollback")
	if bytes.Contains(read("domain/records.gen.go"), []byte("Published")) {
		t.Error("stale field after rollback")
	}
	grail("db:forward")
	if !bytes.Equal(records, read("domain/records.gen.go")) {
		t.Error("schema did not round-trip")
	}
	grail("db:migrate:reset")
	grail("db:check")
	if !bytes.Equal(records, read("domain/records.gen.go")) {
		t.Error("replaying migrations differs from schema load")
	}
}

func TestRevert(t *testing.T) {
	t.Chdir(t.TempDir())
	ctx := t.Context()
	if err := run(ctx, []string{"g", "migration", "AddEmailToPeople", "email:string:uniq"}); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir("db/migrate")
	if err != nil || len(entries) != 1 {
		t.Fatalf("migration files %v, %v", entries, err)
	}
	if err := run(ctx, []string{"g", "revert", entries[0].Name()}); err != nil {
		t.Fatal(err)
	}
	entries, err = os.ReadDir("db/migrate")
	if err != nil || len(entries) != 2 {
		t.Fatalf("migration files %v, %v", entries, err)
	}
	body, err := os.ReadFile("db/migrate/" + entries[1].Name())
	if err != nil {
		t.Fatal(err)
	}
	up, down, ok := strings.Cut(string(body), "---- create above / drop below ----")
	if !ok || !strings.Contains(up, "DROP COLUMN") || !strings.Contains(down, "ADD COLUMN") || !strings.Contains(down, "UNIQUE INDEX") {
		t.Fatalf("unexpected revert:\n%s", body)
	}
}

func TestJoinMigration(t *testing.T) {
	up, _, err := migrationSQL("create_join_table_products_tags", []string{"Product", "Tag"})
	if err != nil || !strings.Contains(up, `PRIMARY KEY ("product_id", "tag_id")`) {
		t.Fatal(up, err)
	}
}

func TestCommandValidation(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	for _, args := range [][]string{{"db:unknown"}, {"db:check", "--step", "2"}, {"db:generate", "--scope", "x"}, {"db:version", "--schema", "missing"}, {"db:migrate:redo", "--version", "2", "--step", "2"}} {
		if err := run(t.Context(), args); err == nil || strings.HasPrefix(err.Error(), "DATABASE_URL") {
			t.Error(args, err)
		}
	}
}
