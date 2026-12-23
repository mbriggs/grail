package main

import (
	"bytes"
	"maps"
	"testing"
)

func TestWorkerGeneration(t *testing.T) {
	t.Parallel()
	app := cli{dir: t.TempDir(), env: map[string]string{"GRAIL_SQLITE_PATH": "app.db"}}
	root := sourceRoot(t, app.dir)
	if err := writeGoMod(root, "example.org/shop", "../.."); err != nil {
		t.Fatal(err)
	}
	if err := writeSkeleton(root, resource{Module: "example.org/shop", SQLite: true}); err != nil {
		t.Fatal(err)
	}
	run := func(name string) error { return app.run(t.Context(), []string{"g", name}) }
	if err := run("worker"); err != nil {
		t.Fatal(err)
	}
	jobs := jobCopies(t, root)
	if len(jobs) == 0 {
		t.Fatal("missing job migrations")
	}
	const path = "cmd/worker/main.go"
	data, err := root.ReadFile(path)
	if err != nil || bytes.Contains(data, []byte("RESET_KEY")) {
		t.Fatal(err, string(data))
	}
	// A route publication failure must undo the password-mail edit too.
	var update scaffoldUpdate
	update.path = "."
	if err := app.passwordWorker(resource{Module: "example.org/shop", Domain: "domain", SQLite: true}, map[string]string{}, &update); err != nil {
		t.Fatal(err)
	}
	if len(update.edits) != 1 || !bytes.Contains(update.edits[0].after, []byte("RESET_KEY")) {
		t.Fatal("missing password mail")
	}
	if err := update.publish(root); err == nil {
		t.Fatal("published routes over a directory")
	}
	if got, readErr := root.ReadFile(path); readErr != nil || !bytes.Equal(got, data) {
		t.Fatal("failed publication left worker changed", readErr)
	}
	custom := append(bytes.Clone(data), []byte("// local changes\n")...)
	if err := root.WriteFile(path, custom, 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"worker", "authentication"} {
		if err := run(name); err == nil {
			t.Fatalf("%s overwrote custom worker", name)
		}
		if got, err := root.ReadFile(path); err != nil || !bytes.Equal(got, custom) || !maps.Equal(jobs, jobCopies(t, root)) {
			t.Fatalf("%s changed application files: %v", name, err)
		}
	}
}
