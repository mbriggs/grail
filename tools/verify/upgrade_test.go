package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpgradeCheckout(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	r := runner{ctx: t.Context(), out: io.Discard}
	if err := r.run("git", "init", "-q", repo); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	if err := r.run("git", "-c", "user.name=Grail", "-c", "user.email=test@example.org", "commit", "--allow-empty", "--no-gpg-sign", "-qm", "base"); err != nil {
		t.Fatal(err)
	}
	head, err := r.command("git", "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	rev := strings.TrimSpace(string(head))
	dir := filepath.Join(root, "prior")
	if err := upgradeCheckout(r, dir, rev); err != nil {
		t.Fatal(err)
	}
	if err := upgradeCheckout(r, dir, rev); err != nil {
		t.Fatal(err)
	}
	if err := upgradeCheckout(r, dir, strings.Repeat("a", 40)); err == nil {
		t.Fatal("accepted wrong revision")
	}
	local := filepath.Join(dir, "extra.go")
	if err := os.WriteFile(local, []byte("package extra"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := upgradeCheckout(r, dir, rev); err == nil {
		t.Fatal("accepted untracked source")
	}
	if data, err := os.ReadFile(local); err != nil || string(data) != "package extra" { //nolint:gosec // Fixture written under t.TempDir above.
		t.Fatal("changed local file", err)
	}
}
