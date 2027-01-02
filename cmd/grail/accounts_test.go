package main

import (
	"go/parser"
	"go/token"
	"os/exec"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testdb"
)

func TestAccountsGeneration(t *testing.T) {
	t.Parallel()
	for name, order := range map[string][]string{"before OAuth": {"accounts", "oauth"}, "after OAuth": {"oauth", "accounts"}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			app, read, _ := liveApp(t, []string{"g", "authentication", "--sqlite"}, []string{"g", order[0], "--sqlite"}, []string{"g", order[1], "--sqlite"}, []string{"db:prepare", "--sqlite", "shop.sqlite3"})
			for path, want := range map[string]string{
				"domain/accounts.go":  "oauth.DisconnectUser(ctx, tx, user.ID)",
				workerQueues:          "accountMail(db, mail)",
				sessionPage:           `"/account"`,
				"cmd/mailers/main.go": `domain.AccountPreview(files, "confirm")`,
				"web/resources.go":    `Resource("account"`,
			} {
				if got := read(path); strings.Count(got, want) != 1 {
					t.Errorf("%s lacks %s\n%s", path, want, got)
				}
			}
			if !strings.Contains(read(sessionPage), "AppsPath()") {
				t.Error("lost the link to connected apps")
			}
			testApp(t, app)
			if err := app.run(t.Context(), []string{"lint"}); err != nil {
				t.Error(err)
			}
			// The same tests pass once the application opens sign-up.
			const path = "web/controllers/accounts_controller.go"
			src := read(path)
			open := strings.Replace(src, "const AllowSignUp = false", "const AllowSignUp = true", 1)
			if open == src {
				t.Fatal("no switch for sign-up")
			}
			if err := sourceRoot(t, app.dir).WriteFile(path, []byte(open), 0600); err != nil {
				t.Fatal(err)
			}
			testApp(t, app)
			if err := app.run(t.Context(), []string{"g", "accounts", "--sqlite"}); err == nil || read(path) != open {
				t.Fatal("a second run replaced the application's code", err)
			}
		})
	}
}

func TestAccountsPostgres(t *testing.T) {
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
	for _, args := range [][]string{{"g", "authentication"}, {"g", "accounts"}, {"db:prepare"}} {
		if err := app.run(t.Context(), args); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), "go", "test", "-v", "./domain", "./web")
	cmd.Dir, cmd.Env = app.dir, app.environ()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, name := range []string{"TestAccounts", "TestAccountLimits", "TestSignUp", "TestAccountRules"} {
		if !strings.Contains(string(out), "--- PASS: "+name+" ") {
			t.Errorf("%s didn't run\n%s", name, out)
		}
	}
}

func TestAccountsPreflight(t *testing.T) {
	t.Parallel()
	app, _, _ := liveApp(t)
	for want, args := range map[string][]string{"generate authentication first": {"g", "accounts", "--sqlite"}, "usage": {"g", "accounts", "--sqlite", "extra"}, "--sqlite": {"g", "accounts"}} {
		if err := app.run(t.Context(), args); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v", args, err)
		}
	}
	for _, route := range []string{`web.NewRoutes(mux).Resource("account", mine)`, `mux.HandleFunc("GET /account", nil)`, `mux.HandleFunc("POST /account/email", nil)`, `mux.Handle("/account/", nil)`} {
		file, err := parser.ParseFile(token.NewFileSet(), "", "package web\nfunc f() { "+route+" }", parser.SkipObjectResolution)
		if err != nil || accountRoute(file) == "" {
			t.Errorf("missed %s: %v", route, err)
		}
	}
	file, err := parser.ParseFile(token.NewFileSet(), "", "package web\nfunc f() { mux.Handle(\"GET /accounts\", nil) }", parser.SkipObjectResolution)
	if err != nil || accountRoute(file) != "" {
		t.Error("took /accounts for /account", err)
	}
}

// An application that changed the generated files still builds, and is told what to add.
func TestAccountsCustomized(t *testing.T) {
	t.Parallel()
	app, read, _ := liveApp(t, []string{"g", "authentication", "--sqlite"}, []string{"db:prepare", "--sqlite", "shop.sqlite3"})
	root := sourceRoot(t, app.dir)
	change := func(path, from, to string) {
		t.Helper()
		src := read(path)
		if strings.Count(src, from) != 1 {
			t.Fatal(path, from)
		}
		if err := root.WriteFile(path, []byte(strings.Replace(src, from, to, 1)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	generate := func(name string) {
		t.Helper()
		if err := app.run(t.Context(), []string{"g", name, "--sqlite"}); err != nil {
			t.Fatal(err)
		}
	}
	build := func() {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "go", "vet", "./...")
		cmd.Dir = app.dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	change("web/resources.go", "// grail:resources", "accounts := 1\n\t_ = accounts\n\t// grail:resources")
	if err := root.RemoveAll("cmd/worker"); err != nil {
		t.Fatal(err)
	}
	generate("accounts")
	build()
	// A mention elsewhere doesn't count, and the import may be there already.
	change("domain/accounts.go", "// AskToMove sends", "// TODO: call oauth.DisconnectUser(ctx, tx, user.ID) when an account is deleted.\nvar _ = oauth.Sweep\n\n// AskToMove sends")
	change("domain/accounts.go", "\t\"github.com/mbriggs/grail/record\"\n", "\t\"github.com/mbriggs/grail/oauth\"\n\t\"github.com/mbriggs/grail/record\"\n")
	change("domain/passwords.go", "func RequestReset(", "// TODO: log oauth.DisconnectUser( calls.\nfunc RequestReset(")
	generate("oauth")
	build()
	if got := read("domain/passwords.go"); strings.Count(got, "if _, err := oauth.DisconnectUser(ctx, tx, user.ID)") != 1 {
		t.Error("a reset leaves apps connected\n" + got)
	}
	if got := read("domain/accounts.go"); strings.Count(got, "if _, err := oauth.DisconnectUser(ctx, tx, user.ID)") != 1 {
		t.Error("a new password leaves apps connected\n" + got)
	}
}
