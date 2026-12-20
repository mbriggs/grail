package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/internal/boot"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/webpush"
)

func TestDeploymentKeys(t *testing.T) {
	t.Setenv("GRAIL_ENV", "production")
	var previous string
	for _, pushOnly := range []bool{false, true} {
		dir := t.TempDir()
		path := filepath.Join(dir, "campfire.env")
		args := []string{path}
		if pushOnly {
			args = []string{"--push-only", path}
		}
		if err := run(args); err != nil {
			t.Fatal(err)
		}
		if err := run(args); !errors.Is(err, os.ErrExist) {
			t.Fatal("accepted an existing deployment file")
		}
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatal("expected private deployment file")
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := root.ReadFile("campfire.env")
		testcases.Close(t, root)
		if err != nil {
			t.Fatal(err)
		}
		keys := make(map[string]string)
		for line := range strings.Lines(string(raw)) {
			name, value, _ := strings.Cut(strings.TrimSpace(line), "=")
			keys[name] = value
		}
		if pushOnly {
			if len(keys) != 2 || keys["SECRET_KEY_BASE"] != "" {
				t.Fatal("expected only push keys")
			}
		} else {
			t.Setenv("SECRET_KEY_BASE", keys["SECRET_KEY_BASE"])
			if _, webKeysErr := boot.WebKeys(); webKeysErr != nil || len(keys) != 3 {
				t.Fatal("missing deployment keys")
			}
		}
		sender, err := webpush.New(keys["VAPID_PRIVATE_KEY"], "mailto:ops@example.org")
		if err != nil || sender.PublicKey() != keys["VAPID_PUBLIC_KEY"] || sender.PublicKey() == previous {
			t.Fatal("expected a fresh matching key pair")
		}
		previous = sender.PublicKey()
	}
}
