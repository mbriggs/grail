package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestJobHelpNeverConnects(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"jobs:pause", "jobs:resume", "jobs:clear-ready", "jobs:retry"} {
		var out bytes.Buffer
		if err := jobs(t.Context(), "invalid connection string", []string{op, "--help"}, &out); err != nil || !strings.Contains(out.String(), op) {
			t.Errorf("%s: %v %q", op, err, out.String())
		}
	}
}

func TestServerAddress(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	app := cli{dir: dir, env: map[string]string{"GOWORK": "off"}}
	for name, data := range map[string]string{"go.mod": "module testapp\n", "main.go": `package main
import "os"
func main(){if err:=os.WriteFile("listen",[]byte(os.Getenv("GRAIL_ADDR")),0600);err!=nil{panic(err)}}`} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		addr string
		want string
		args []string
	}{
		{addr: "", args: nil, want: "127.0.0.1:3000"},
		{addr: "localhost:4567", args: nil, want: "localhost:4567"},
		{addr: "localhost:4567", args: []string{"-p", "8000"}, want: "localhost:8000"},
		{addr: "localhost:4567", args: []string{"-b", "::1"}, want: "[::1]:4567"},
		{addr: ":3000", args: nil, want: ":3000"},
		{addr: ":3000", args: []string{"-b", "127.0.0.1"}, want: "127.0.0.1:3000"},
	} {
		app.env["GRAIL_ADDR"] = tc.addr
		if err := app.run(t.Context(), append([]string{"s", "--no-reload"}, tc.args...)); err != nil {
			t.Fatal(err)
		}
		got, err := readSource(dir, "listen")
		if err != nil || string(got) != tc.want {
			t.Errorf("%v: %q, %v", tc.args, got, err)
		}
	}
	for _, args := range [][]string{{"-b", ""}, {"--binding="}, {"-p", "65536"}, {"-p", "-1"}, {"--worker="}, {"--worker", "../jobs"}, {"--worker", "./..."}, {"--worker", "./../jobs"}} {
		if err := app.run(t.Context(), append([]string{"server"}, args...)); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}

func TestCopyUsage(t *testing.T) {
	t.Parallel()
	app := cli{dir: t.TempDir()}
	for _, args := range [][]string{{"g", "copy"}, {"g", "copy", "audit"}, {"generate", "copy", "audit", "db", "extra"}} {
		if err := app.run(t.Context(), args); err == nil || !strings.Contains(err.Error(), "grail generate copy SCOPE SOURCE") {
			t.Errorf("%q: %v", args, err)
		}
	}
}

func TestNewAppTidyEnvironment(t *testing.T) {
	t.Parallel()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	app := cli{dir: t.TempDir(), env: map[string]string{"GOFLAGS": "-grail-invalid-tidy-option", "GRAIL_ROOT": root}}
	err = app.run(t.Context(), []string{"new", "shop"})
	if err == nil || !strings.Contains(err.Error(), "grail-invalid-tidy-option") {
		t.Fatalf("tidy ignored GOFLAGS: %v", err)
	}
	if files, readDirErr := os.ReadDir(app.dir); readDirErr != nil || len(files) != 0 {
		t.Fatalf("failed generation left %v: %v", files, readDirErr)
	}
	delete(app.env, "GOFLAGS")
	if runErr := app.run(t.Context(), []string{"new", "shop"}); runErr != nil {
		t.Fatal(runErr)
	}
	settings, err := (cli{dir: app.path("shop")}).readPackages()
	if err != nil || len(settings.Records) != 1 {
		t.Fatal(settings, err)
	}
	mod, err := os.ReadFile(app.path("shop/go.mod"))
	if err != nil || !strings.HasPrefix(string(mod), "module shop\n") {
		t.Fatalf("retry with default module got %q: %v", mod, err)
	}
}

func TestCommandHelp(t *testing.T) {
	t.Parallel()
	for _, file := range []string{"", "shop.sqlite"} {
		app := cli{dir: t.TempDir(), env: map[string]string{"GRAIL_SQLITE_PATH": file, "DATABASE_URL": "invalid"}}
		for _, cmd := range []string{"new", "server", "db:migrate", "db:seed", "db:backup", "db:drop", "g", "generate scaffold", "g migration --sqlite", "g authentication", "g install"} {
			if err := app.run(t.Context(), strings.Fields(cmd+" --help")); err != nil {
				t.Errorf("%s (sqlite %q): %v", cmd, file, err)
			}
		}
		files, err := os.ReadDir(app.dir)
		if err != nil || len(files) != 0 {
			t.Fatal(files, err)
		}
	}
}
