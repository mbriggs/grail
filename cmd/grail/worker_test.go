package main

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"strings"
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
	if err = app.passwordWorker(resource{Module: "example.org/shop", Domain: "domain", SQLite: true}, map[string]string{}, &update); err != nil {
		t.Fatal(err)
	}
	if len(update.edits) != 1 || !bytes.Contains(update.edits[0].after, []byte("RESET_KEY")) {
		t.Fatal("missing password mail")
	}
	if err = update.publish(root); err == nil {
		t.Fatal("published routes over a directory")
	}
	if got, readErr := root.ReadFile(path); readErr != nil || !bytes.Equal(got, data) {
		t.Fatal("failed publication left worker changed", readErr)
	}
	// A worker from before queues received the mail delivery upgrades too.
	earlier, err := resource{Module: "example.org/shop", SQLite: true}.render("worker_before_mail")
	if err != nil {
		t.Fatal(err)
	}
	const polls = "package main\n\nimport (\n\t\"github.com/mbriggs/grail/job\"\n\t\"github.com/mbriggs/grail/record\"\n)\n\n// The generated func queues(db record.DB) (job.Worker, error) calls ours.\nfunc queues(db record.DB) (job.Worker, error) {\n\treturn mine(db)\n}\n"
	current, err := root.ReadFile(workerQueues)
	if err != nil {
		t.Fatal(err)
	}
	for name, src := range map[string][]byte{path: earlier, workerQueues: []byte(polls)} {
		if err = root.WriteFile(name, src, 0600); err != nil {
			t.Fatal(err)
		}
	}
	update = scaffoldUpdate{}
	if err = app.passwordWorker(resource{Module: "example.org/shop", Domain: "domain", SQLite: true}, map[string]string{}, &update); err != nil {
		t.Fatal(err)
	}
	upgraded := string(update.edits[0].after)
	if len(update.edits) != 2 || !strings.Contains(upgraded, "\nfunc queues(db record.DB, mail *mailer.Delivery) (") || !strings.Contains(upgraded, `"github.com/mbriggs/grail/mailer"`) || !strings.Contains(upgraded, "return mine(db)") {
		t.Fatal(upgraded)
	}
	for name, src := range map[string]string{
		"no queues":      "package main",
		"an alias":       strings.Replace(polls, "\t\"github.com/mbriggs/grail/record\"", "\tdelivery \"github.com/mbriggs/grail/mailer\"\n\t\"github.com/mbriggs/grail/record\"", 1),
		"another mailer": strings.Replace(polls, "\t\"github.com/mbriggs/grail/record\"", "\t\"example.org/mailer\"\n\t\"github.com/mbriggs/grail/record\"", 1),
		"a syntax error": "package main\nfunc",
	} {
		if got, mailErr := acceptMail([]byte(src)); mailErr == nil {
			t.Fatalf("accepted %s: %s", name, got)
		}
	}
	taken, err := acceptMail([]byte(strings.Replace(polls, "return mine(db)", "mail := 1\n\treturn mine(db, mail)", 1)))
	if err != nil || !strings.Contains(string(taken), "db record.DB, _ *mailer.Delivery") {
		t.Fatal(string(taken), err)
	}
	if err = root.WriteFile(workerQueues, current, 0600); err != nil {
		t.Fatal(err)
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

// A worker from before the limit on closing its pool still gets password mail.
func TestPasswordMailInEarlierWorker(t *testing.T) {
	t.Parallel()
	for i, lite := range []bool{false, true, false, true, false, true} {
		dir := t.TempDir()
		bare := resource{Module: "example.org/shop", SQLite: lite}
		src, err := bare.render([]string{"worker_before_close", "worker_before_recipients", "worker_before_guard"}[i/2])
		if err != nil {
			t.Fatal(err)
		}
		polls, err := bare.render("queues")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "cmd/worker"), 0o700); err != nil {
			t.Fatal(err)
		}
		for path, data := range map[string][]byte{workerMain: src, workerQueues: polls} {
			if err := os.WriteFile(filepath.Join(dir, path), data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		var update scaffoldUpdate
		r := resource{Module: bare.Module, Domain: "domain", SQLite: lite}
		if err := (cli{dir: dir}).passwordWorker(r, map[string]string{}, &update); err != nil {
			t.Fatal(err)
		}
		if len(update.edits) != 1 || !bytes.Contains(update.edits[0].after, []byte("RESET_KEY")) {
			t.Fatal("missing password mail")
		}
	}
}
