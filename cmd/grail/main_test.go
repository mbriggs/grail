package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testcases"
)

func TestStore(t *testing.T) {
	t.Parallel()
	raw := os.Getenv("GRAIL_TEST_URL")
	if raw == "" {
		t.Skip("set GRAIL_TEST_URL to run PostgreSQL integration tests")
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	appDir := t.TempDir()
	env := map[string]string{"GRAIL_SQLITE_PATH": ""}
	app := cli{dir: appDir, env: env}
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	goCmd := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "go", args...)
		cmd.Dir = appDir
		cmd.Env = app.environ()
		if out, combinedOutputErr := cmd.CombinedOutput(); combinedOutputErr != nil {
			t.Fatalf("go %v: %s", args, out)
		}
	}
	writeTestModule(t, appDir, "example.com/store", root)
	grail := func(args ...string) { t.Helper(); check(app.run(ctx, args)) }
	u, err := url.Parse(raw)
	check(err)
	name := "store_" + strings.ToLower(rand.Text())
	u.Path = "/" + name
	env["DATABASE_URL"] = u.String()
	env["GRAIL_ENV"] = "development"
	env["GRAIL_CONFIRM_DROP"] = ""
	if os.Getenv("GRAIL_TEST_EPHEMERAL") != "1" {
		admin, err := pgx.Connect(ctx, raw)
		check(err)
		t.Cleanup(func() {
			defer testcases.CloseContext(t, admin)
			if _, err := admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+name); err != nil {
				t.Error(err)
			}
		})
	}
	grail("db:create")
	check(os.MkdirAll(filepath.Join(appDir, "db"), 0755))
	original := []byte("-- snapshot awaiting prepare\n")
	check(os.WriteFile(filepath.Join(appDir, "db/schema.sql"), original, 0644))
	grail("db:migrate")
	if body, err := os.ReadFile(filepath.Join(appDir, "db/schema.sql")); err != nil || !bytes.Equal(body, original) {
		t.Fatal("empty migration overwrote pending snapshot", err)
	}
	grail("g", "model", "Person", "email:string:uniq")
	grail("g", "model", "Post", "person:references", "title:string")
	grail("g", "migration", "AddPublishedToPosts", "published:boolean")
	grail("db:prepare")
	for _, path := range []string{"db/schema.sql", "domain/records.gen.go"} {
		info, err := os.Stat(filepath.Join(appDir, path))
		check(err)
		if info.Mode().Perm() != 0644 {
			t.Errorf("%s mode %o", path, info.Mode().Perm())
		}
	}
	read := func(p string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(appDir, p))
		check(err)
		return b
	}
	records := read("domain/records.gen.go")
	for _, s := range []string{"type Person struct", "PersonID", "db:\"person_id\"", "*bool"} {
		if !strings.Contains(string(records), s) {
			t.Fatalf("missing %s in %s", s, records)
		}
	}
	goCmd("test", "-trimpath", "-count=1", "-gcflags=-N -l -dwarf=false", "-ldflags=-s -w", "./...")
	grail("db:generate", "--check")
	const path = "domain/records.gen.go"
	stale := append([]byte{}, records...)
	stale = append(stale, []byte("// obsolete field\n")...)
	check(os.WriteFile(filepath.Join(appDir, path), stale, 0600))
	if app.run(ctx, []string{"db:generate", "--check"}) == nil || !bytes.Equal(stale, read(path)) {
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
		if app.run(ctx, []string{op}) == nil {
			t.Fatalf("unconfirmed %s succeeded", op)
		}
	}
	grail("db:check")
	env["GRAIL_CONFIRM_DROP"] = name
	env["GRAIL_ENV"] = "test"
	if app.run(ctx, []string{"db:drop"}) == nil {
		t.Fatal("cross-environment drop succeeded")
	}
	env["GRAIL_ENV"] = "development"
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
	t.Parallel()
	dir := t.TempDir()
	app := cli{dir: dir}
	ctx := t.Context()
	if err := app.run(ctx, []string{"g", "migration", "AddEmailToPeople", "email:string:uniq"}); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "db/migrate"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("migration files %v, %v", entries, err)
	}
	if runErr := app.run(ctx, []string{"g", "revert", entries[0].Name()}); runErr != nil {
		t.Fatal(runErr)
	}
	entries, err = os.ReadDir(filepath.Join(dir, "db/migrate"))
	if err != nil || len(entries) != 2 {
		t.Fatalf("migration files %v, %v", entries, err)
	}
	body, err := os.ReadFile(filepath.Join(dir, "db/migrate", entries[1].Name()))
	if err != nil {
		t.Fatal(err)
	}
	up, down, ok := strings.Cut(string(body), "---- create above / drop below ----")
	if !ok || !strings.Contains(up, "DROP COLUMN") || !strings.Contains(down, "ADD COLUMN") || !strings.Contains(down, "UNIQUE INDEX") {
		t.Fatalf("unexpected revert:\n%s", body)
	}
}

func TestJoinMigration(t *testing.T) {
	t.Parallel()
	up, _, err := migrationSQL("create_join_table_products_tags", []string{"Product", "Tag"})
	if err != nil || !strings.Contains(up, `PRIMARY KEY ("product_id", "tag_id")`) {
		t.Fatal(up, err)
	}
}

func TestCommandValidation(t *testing.T) {
	t.Parallel()
	app := cli{env: map[string]string{"DATABASE_URL": ""}}
	for _, args := range [][]string{{"db:unknown"}, {"db:check", "--step", "2"}, {"db:generate", "--scope", "x"}, {"db:version", "--schema", "missing"}, {"db:migrate:redo", "--version", "2", "--step", "2"}} {
		if err := app.run(t.Context(), args); err == nil || strings.HasPrefix(err.Error(), "DATABASE_URL") {
			t.Error(args, err)
		}
	}
}

func writeTestModule(t *testing.T, dir, modPath, root string) {
	t.Helper()
	rawMod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	rawSum, err := os.ReadFile(filepath.Join(root, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	replaceTarget := root
	if strings.ContainsAny(replaceTarget, " \t\"") {
		replaceTarget = strconv.Quote(replaceTarget)
	}
	body := strings.Replace(string(rawMod), "module github.com/mbriggs/grail\n", "module "+modPath+"\n", 1) +
		"\nrequire github.com/mbriggs/grail v0.0.0\n\nreplace github.com/mbriggs/grail => " + replaceTarget + "\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.sum"), rawSum, 0644); err != nil {
		t.Fatal(err)
	}
}
