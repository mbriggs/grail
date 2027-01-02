package main

import (
	"bytes"
	"maps"
	"os"
	"os/exec"
	"regexp"
	"slices"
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
	if err := app.run(t.Context(), []string{"lint"}); err != nil {
		t.Error(err)
	}
	build := exec.CommandContext(t.Context(), "go", "vet", "./...")
	build.Dir = app.dir
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// An application from before the connected apps page gets what a new one has, and keeps
// what it changed or removed.
func TestOAuthUpgrade(t *testing.T) {
	t.Parallel()
	app, read, _ := liveApp(t, []string{"g", "authentication", "--sqlite"}, []string{"g", "oauth", "--sqlite"}, []string{"db:prepare", "--sqlite", "shop.sqlite3"})
	const account, example = "web/views/session/show.html.grail", "web/controllers/api/account_controller.go"
	root := sourceRoot(t, app.dir)
	again := func() {
		t.Helper()
		if err := app.run(t.Context(), []string{"g", "oauth", "--sqlite"}); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, src string) {
		t.Helper()
		if err := root.WriteFile(path, []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	paths := append(slices.Collect(maps.Keys(connectedAppsFiles)), oauthRoutesSource, account, applicationController, oauthClientCommand)
	files := map[string]string{}
	for _, path := range paths {
		files[path] = read(path)
	}
	expect := func() {
		t.Helper()
		for _, path := range paths {
			if got := read(path); got != files[path] {
				t.Errorf("%s changed\n%s", path, got)
			}
		}
	}
	again()
	expect()

	first, err := (resource{Module: "example.org/shop", SQLite: true}).render("oauth_client.v1")
	if err != nil {
		t.Fatal(err)
	}
	for path := range connectedAppsFiles {
		if err := root.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	old := map[string]string{oauthClientCommand: string(first), applicationController: strings.Replace(files[applicationController], appsMethod, "", 1), account: strings.Replace(files[account], appsLink+"\n", "", 1),
		oauthRoutesSource: strings.Replace(files[oauthRoutesSource], "\tweb.NewRoutes(mux).Resource(\"connected-apps\", controllers.ConnectedApps(app, server))\n", "", 1)}
	for path, src := range old {
		if src == files[path] {
			t.Fatal("nothing to upgrade in", path)
		}
		write(path, src)
	}
	again()
	expect()

	// An edited command stays, and gets a note. What the application moved or removed
	// doesn't come back, even the controller that has the settings.
	files[oauthClientCommand] = strings.Replace(string(first), "Redirects: os.Args[2:]", "Redirects: os.Args[2:], Confidential: true", 1)
	write(oauthClientCommand, files[oauthClientCommand])
	if after, err := (resource{Module: "example.org/shop", SQLite: true}).upgradeClientCommand([]byte(files[oauthClientCommand])); err != nil || after != nil || files[oauthClientCommand] == string(first) {
		t.Error("took an edited command for the new one", string(after), err)
	}
	gone := []string{example, "web/views.go", "web/assets/app.css", oauthController}
	for _, path := range gone {
		if err := root.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := root.Remove(connectedAppsController); err != nil {
		t.Fatal(err)
	}
	again()
	expect()
	for _, path := range gone {
		if _, err := root.Stat(path); !os.IsNotExist(err) {
			t.Error("brought back", path, err)
		}
	}

	// An application with a page of its own keeps it, and only gets the command.
	const command, page = "cmd/replace-oauth-secret/main.go", "web/views/connected_apps/index.html.grail"
	for _, path := range []string{command, page} {
		if err := root.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	files[connectedAppsController], files[page] = "package controllers\n\n// Ours.\n", ""
	files[account], files[oauthRoutesSource], files[applicationController] = old[account], old[oauthRoutesSource], old[applicationController]
	for _, path := range []string{connectedAppsController, account, oauthRoutesSource, applicationController} {
		write(path, files[path])
	}
	again()
	if _, err := root.Stat(page); !os.IsNotExist(err) {
		t.Error("wrote a second page", err)
	}
	write(page, "")
	expect()
}

// Older pages need changes before an app's ID can be a web address.
func TestDocumentNotes(t *testing.T) {
	t.Parallel()
	r := resource{Module: "example.org/shop", Domain: "domain"}
	approval, err := r.render("oauth_controller")
	if err != nil {
		t.Fatal(err)
	}
	apps, err := r.render("connected_apps_controller")
	if err != nil {
		t.Fatal(err)
	}
	if notes := documentNotes(approval, apps); len(notes) != 0 {
		t.Error("new pages need a change:", notes)
	}
	oldApproval := bytes.ReplaceAll(approval, []byte("oauth-ask"), []byte("other"))
	oldApps := []byte(`app, err := c.Server.Disconnect(ctx, c.UserID, c.Request.PathValue("id"))`)
	if notes := documentNotes(oldApproval, oldApps); len(notes) != 2 {
		t.Error("got", notes)
	}
	if notes := documentNotes(nil, nil); len(notes) != 0 {
		t.Error("an application without the pages got", notes)
	}
}

// The commands give a program its ID and secret, each alone on standard output.
func TestOAuthCommands(t *testing.T) {
	t.Parallel()
	app, _, _ := liveApp(t, []string{"g", "authentication", "--sqlite"}, []string{"g", "oauth", "--sqlite"}, []string{"db:prepare", "--sqlite", "shop.sqlite3"})
	run := func(name string, args ...string) (string, error) {
		cmd := exec.CommandContext(t.Context(), "go", append([]string{"run", "./cmd/" + name}, args...)...) //nolint:gosec // The test names the commands.
		cmd.Dir = app.dir
		cmd.Env = append(cmd.Environ(), "GRAIL_ENV=development", "GRAIL_SQLITE_PATH=shop.sqlite3", "OAUTH_ISSUER=https://shop.example")
		out, err := cmd.Output()
		return strings.TrimSpace(string(out)), err
	}
	token := regexp.MustCompile(`\A[A-Za-z0-9_-]{43}\z`)
	id, err := run("create-oauth-client", "--confidential", "--scope", "account.read", "Billing", "https://billing.example/callback")
	if err != nil || !token.MatchString(id) {
		t.Fatal(id, err)
	}
	secret, err := run("replace-oauth-secret", "--keep", "24h", id)
	if err != nil || !token.MatchString(secret) || secret == id {
		t.Fatal(secret, err)
	}
	for _, args := range [][]string{{}, {id}, {"--keep", "24h"}, {"--keep", "0", "--"}, {"--keep", "500ms", id}, {"--keep", "-1s", id}, {id, "--keep", "24h"}, {"--keep", "0", "-" + strings.Repeat("x", 42)}} {
		if out, err := run("replace-oauth-secret", args...); err == nil || out != "" {
			t.Error(args, out)
		}
	}
	for _, name := range []string{"create-oauth-client", "replace-oauth-secret"} {
		if out, err := run(name, "--help"); err != nil || out != "" {
			t.Error(name, out, err)
		}
	}
	for _, args := range [][]string{{}, {"--confidential"}, {"--scope", "unknown", "Billing", "https://billing.example/callback"}, {"--machine", "Export"}} {
		if out, err := run("create-oauth-client", args...); err == nil || out != "" {
			t.Error(args, out)
		}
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
	for _, name := range []string{"TestConnectApp", "TestAPIToken", "TestConnectedApps", "TestPasswordResetDisconnectsApps"} {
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
		"domain/passwords.go": "package domain\n\nfunc replace() { oauth.DisconnectUser() }\n",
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
	if err != nil || len(update.edits) != 0 || len(notes) != 4 {
		t.Fatal(update.edits, notes, err)
	}
	if got, err := addSweep([]byte("package main // has oauth.Sweep(db)")); err != nil || got == nil {
		t.Error(string(got), err)
	}
}
