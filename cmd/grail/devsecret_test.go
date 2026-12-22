package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
)

func TestStoredSecret(t *testing.T) {
	t.Parallel()
	cache, app := t.TempDir(), t.TempDir()
	// Servers starting together must agree on one key.
	got := make([]string, 16)
	var group sync.WaitGroup
	for i := range got {
		group.Go(func() {
			var err error
			if got[i], err = storedSecret(cache, app); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	for _, secret := range got {
		if secret != got[0] || len(secret) != 64 {
			t.Fatal("servers disagree", got)
		}
	}
	dir := filepath.Join(cache, "grail", "development-keys")
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	if left, readErr := os.ReadDir(app); readErr != nil || len(left) != 0 {
		t.Error("wrote inside the app", left, readErr)
	}
	info, err := files[0].Info()
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		t.Error("others can read the key", info.Mode(), err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(app, link); err != nil {
		t.Skip(err)
	}
	if secret, err := storedSecret(cache, link); err != nil || secret != got[0] {
		t.Error("a link to the app changed its key", err)
	}
	if secret, err := storedSecret(cache, t.TempDir()); err != nil || secret == got[0] {
		t.Error("two apps share a key", err)
	}
	path := filepath.Join(dir, files[0].Name())
	refused := func(problem string) {
		t.Helper()
		if secret, err := storedSecret(cache, app); err == nil || secret != "" || !strings.Contains(err.Error(), path) {
			t.Error("accepted "+problem, err)
		}
	}
	if runtime.GOOS != "windows" {
		// #nosec G302 -- The test needs a key that others can read.
		if err := os.Chmod(path, 0644); err != nil {
			t.Fatal(err)
		}
		refused("a key that others can read")
	}
	for problem, text := range map[string]string{"a short key": "short", "a long key": got[0] + "00", "text": strings.Repeat("x", 64)} {
		if err := errors.Join(os.Remove(path), os.WriteFile(path, []byte(text), 0600)); err != nil {
			t.Fatal(err)
		}
		refused(problem)
	}
	other := filepath.Join(t.TempDir(), "key")
	if err := errors.Join(os.WriteFile(other, []byte(got[0]), 0600), os.Remove(path), os.Symlink(other, path)); err != nil {
		t.Fatal(err)
	}
	refused("a link")
}

func TestSecretStaysOutOfApp(t *testing.T) {
	t.Parallel()
	app, outside := t.TempDir(), t.TempDir()
	inside := filepath.Join(app, ".cache")
	if err := os.Mkdir(inside, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(outside, "cache")
	if err := os.Symlink(inside, link); err != nil {
		t.Skip(err)
	}
	for _, cache := range []string{inside, link} {
		if secret, err := storedSecret(cache, app); err == nil || secret != "" {
			t.Errorf("saved a key inside the app through %s", cache)
		}
	}
	if err := filepath.WalkDir(app, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			t.Error("left", path)
		}
		return err
	}); err != nil {
		t.Error(err)
	}
	// A name that only starts like the app's is somewhere else.
	if _, err := storedSecret(app+"-cache", app); err != nil {
		t.Error(err)
	}
	if err := os.RemoveAll(app + "-cache"); err != nil {
		t.Error(err)
	}
}

func TestServerSecret(t *testing.T) {
	// The builds below still need the real Go directories.
	names := []string{"GOCACHE", "GOENV", "GOMODCACHE", "GOPATH"}
	values, err := testcases.GoCommand(t.Context(), append([]string{"env"}, names...)...).Output()
	if err != nil {
		t.Fatal(err)
	}
	for i, value := range strings.Split(strings.TrimSpace(string(values)), "\n") {
		t.Setenv(names[i], strings.TrimSpace(value))
	}
	home := t.TempDir()
	for _, name := range []string{"HOME", "XDG_CACHE_HOME", "LocalAppData"} {
		t.Setenv(name, home)
	}
	t.Setenv(secretEnv, "") // Restores the value after the test.
	if err := os.Unsetenv(secretEnv); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	const program = `package main

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	key, set := os.LookupEnv("SECRET_KEY_BASE")
	if !set { key = "unset" }
	name := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	if os.WriteFile("new-"+name, []byte(key), 0600) != nil || os.Rename("new-"+name, name+".key") != nil { os.Exit(8) }
	// The first exit stops the other process, so wait for both keys.
	for i := 0; i < 200; i++ {
		if found, _ := filepath.Glob("*.key"); len(found) == 2 { os.Exit(7) }
		time.Sleep(50 * time.Millisecond)
	}
	os.Exit(9)
}
`
	if err := os.Mkdir(filepath.Join(dir, "jobs"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"go.mod": "module demo\n", "main.go": program, "jobs/main.go": program} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	serve := func(env map[string]string) string {
		t.Helper()
		app := cli{dir: dir, env: map[string]string{"GOWORK": "off", "GRAIL_ADDR": "127.0.0.1:0", "GRAIL_ENV": ""}}
		for name, value := range env {
			app.env[name] = value
		}
		if err := app.server(t.Context(), []string{"--no-reload", "--worker", "./jobs"}); err == nil || !strings.Contains(err.Error(), "exit status 7") {
			t.Fatal(err)
		}
		var keys [2]string
		for i, name := range []string{"app.key", "worker.key"} {
			path := filepath.Join(dir, name)
			// #nosec G304 -- The test owns this directory.
			key, err := os.ReadFile(path)
			if err = errors.Join(err, os.Remove(path)); err != nil {
				t.Fatal(err)
			}
			keys[i] = string(key)
		}
		if keys[0] != keys[1] {
			t.Error("the app and worker got different keys", keys)
		}
		return keys[0]
	}
	first := serve(nil)
	if len(first) != 64 || serve(nil) != first {
		t.Error("the key changed when the server restarted", first)
	}
	for name, tc := range map[string]struct {
		env  map[string]string
		want string
	}{
		"production": {map[string]string{"GRAIL_ENV": "production"}, "unset"},
		"test":       {map[string]string{"GRAIL_ENV": "test"}, "unset"},
		"configured": {map[string]string{secretEnv: "mine"}, "mine"},
		"empty":      {map[string]string{secretEnv: ""}, ""},
	} {
		if got := serve(tc.env); got != tc.want {
			t.Errorf("%s: app got %q", name, got)
		}
	}
	// Without storage the server still starts and gives both processes one key.
	if err := os.RemoveAll(home); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(home, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got := serve(nil); len(got) != 64 || got == first {
		t.Error("no key without storage", got)
	}
}
