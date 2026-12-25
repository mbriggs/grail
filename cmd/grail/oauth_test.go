package main

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testdb"
)

func TestOAuthGeneration(t *testing.T) {
	t.Parallel()
	app, read, live := liveApp(t, []string{"g", "authentication", "--sqlite"}, []string{"g", "oauth", "--sqlite"}, []string{"db:prepare", "--sqlite", "shop.sqlite3"})
	for path, want := range map[string]string{ //nolint:gosec // Code to look for, not credentials.
		routesPath:            "oauthRoutes(mux, public, app)",
		"domain/passwords.go": "oauth.DisconnectUser(ctx, tx, user.ID)",
		workerQueues:          "job.MaintenancePoll(oauth.Sweep(db))",
	} {
		if got := read(path); strings.Count(got, want) != 1 {
			t.Errorf("%s lacks %s\n%s", path, want, got)
		}
	}
	// Tables that a package owns aren't the application's records.
	if records := read("domain/records.gen.go"); strings.Contains(records, "Oauth") {
		t.Error("generated records for the package's tables")
	}
	testApp(t, app)
	// Either generator can come first.
	if err := live(); err != nil {
		t.Fatal(err)
	}
	if routes := read(routesPath); strings.Index(routes, "app.Streams, err =") > strings.Index(routes, "oauthRoutes(") {
		t.Error("the approval page copied the app before its streams were ready")
	}
	build := exec.CommandContext(t.Context(), "go", "vet", "./...")
	build.Dir = app.dir
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if err := app.run(t.Context(), []string{"g", "oauth", "--sqlite"}); err == nil || !strings.Contains(err.Error(), "refusing to overwrite") {
		t.Error("replaced the application's files", err)
	}
}

// The generated tests skip PostgreSQL without a database, so give them one.
func TestOAuthPostgres(t *testing.T) {
	t.Parallel()
	dsn := testdb.Postgres(t).Config().ConnString()
	app := cli{dir: t.TempDir(), env: map[string]string{"GRAIL_SQLITE_PATH": "", "DATABASE_URL": dsn, "GRAIL_APP_TEST_URL": dsn, "GRAIL_ENV": "development"}}
	root := sourceRoot(t, app.dir)
	if err := writeGoMod(root, "example.org/shop", "../.."); err != nil {
		t.Fatal(err)
	}
	if err := writeSkeleton(root, resource{Module: "example.org/shop"}); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"g", "authentication"}, {"g", "oauth"}, {"db:prepare"}} {
		if err := app.run(t.Context(), args); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), "go", "test", "-v", "./...")
	cmd.Dir, cmd.Env = app.dir, app.environ()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, name := range []string{"TestConnectApp", "TestAPIToken", "TestPasswordResetDisconnectsApps"} {
		if !strings.Contains(string(out), "--- PASS: "+name) {
			t.Errorf("%s didn't run\n%s", name, out)
		}
	}
}

func TestOAuthRefusals(t *testing.T) {
	t.Parallel()
	app, _, _ := liveApp(t)
	for want, args := range map[string][]string{"generate authentication first": {"g", "oauth", "--sqlite"}, "usage": {"g", "oauth", "--sqlite", "extra"}, "--sqlite": {"g", "oauth"}} {
		if err := app.run(t.Context(), args); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v", args, err)
		}
	}
}

// Each edit finds its own place, or leaves a customized file alone and says what to add.
func TestOAuthEdits(t *testing.T) {
	t.Parallel()
	root := sourceRoot(t, t.TempDir())
	files := map[string]string{
		routesPath:            "package web\n\nfunc Routes() { mine() }\n",
		"domain/passwords.go": "package domain\n\n// Calls oauth.DisconnectUser( already.\n",
		workerQueues:          "package main\n\nimport \"github.com/mbriggs/grail/job\"\n\nfunc queues() (job.Worker, error) {\n\treturn job.Worker{}, nil\n}\n",
	}
	for _, dir := range []string{"web", "domain", "cmd/worker"} {
		if err := root.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for path, src := range files {
		if err := root.WriteFile(path, []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	update, notes, err := oauthEdits(root, "domain")
	if err != nil || len(update.edits) != 0 || len(notes) != 2 {
		t.Fatal(update.edits, notes, err)
	}
	if got, err := addSweep([]byte("package main // has oauth.Sweep(db)")); err != nil || got == nil {
		t.Error(string(got), err)
	}
}
