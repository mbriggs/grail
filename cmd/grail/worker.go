package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/format"
	"os"
	"slices"
	"strings"
)

const workerMain = "cmd/worker/main.go"
const workerQueues = "cmd/worker/queues.go"

func (c cli) worker(ctx context.Context, dir string, args []string) (result error) {
	lite := slices.Equal(args, []string{"--sqlite"})
	if len(args) > 0 && !lite {
		return errors.New("usage: grail generate worker [--sqlite]")
	}
	if err := c.checkBootDatabase(lite); err != nil {
		return err
	}
	module, err := c.applicationModule()
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(c.path("."))
	if err != nil {
		return err
	}
	defer closeResource(root, &result)
	if _, err := root.Stat("internal/boot/database.go"); err != nil {
		return err
	}
	r := resource{Module: module, SQLite: lite}
	files := map[string][]byte{}
	for path, name := range map[string]string{workerMain: "worker", workerQueues: "queues"} {
		data, err := r.render(name)
		if err != nil {
			return err
		}
		files[path] = data
	}
	return withJobMigrations(dir, lite, func() error {
		return writeScaffold(root, "", files, scaffoldUpdate{tidy: func() error { return c.tidyModule(ctx, c.path(".")) }})
	})
}

// Authentication may replace the generated entry point. Application polls
// live in queues.go and are never regenerated.
func (c cli) passwordWorker(r resource, plans map[string]string, update *scaffoldUpdate) error {
	src, err := readSource(c.path("."), workerMain)
	if os.IsNotExist(err) {
		plans[workerMain] = "worker"
		plans[workerQueues] = "queues"
		return nil
	}
	if err != nil {
		return err
	}
	bare := resource{Module: r.Module, SQLite: r.SQLite}
	current, err := bare.render("worker")
	if err != nil {
		return err
	}
	earlier, err := bare.render("worker_before_mail")
	if err != nil {
		return err
	}
	if !bytes.Equal(src, current) && !bytes.Equal(src, earlier) {
		return errors.New("authentication needs the generated cmd/worker/main.go; move application polls to cmd/worker/queues.go")
	}
	polls, err := readSource(c.path("."), workerQueues)
	if err != nil {
		return err
	}
	if bytes.Equal(src, earlier) {
		passed, mailErr := acceptMail(polls)
		if mailErr != nil {
			return mailErr
		}
		update.edits = append(update.edits, sourceEdit{path: workerQueues, before: polls, after: passed})
	}
	after, err := r.render("worker")
	if err != nil {
		return err
	}
	update.edits = append(update.edits, sourceEdit{path: workerMain, before: src, after: after})
	return nil
}

// acceptMail lets an earlier queues.go receive the mail delivery that main.go now
// passes to it, and leaves the application's polls alone.
func acceptMail(polls []byte) ([]byte, error) {
	const before, after = "func queues(db record.DB) (", "func queues(db record.DB, mail *mailer.Delivery) ("
	const queue, delivery = `"github.com/mbriggs/grail/job"`, `"github.com/mbriggs/grail/mailer"`
	src := string(polls)
	if !strings.Contains(src, before) || !strings.Contains(src, queue) {
		return nil, errors.New("change queues in cmd/worker/queues.go to accept (db record.DB, mail *mailer.Delivery), and cmd/worker/main.go to match a new application")
	}
	src = strings.Replace(src, before, after, 1)
	if !strings.Contains(src, delivery) {
		src = strings.Replace(src, queue, queue+"\n\t"+delivery, 1)
	}
	return format.Source([]byte(src))
}

func withJobMigrations(dir string, lite bool, publish func() error) error {
	packages := []string{"job"}
	if lite {
		packages = []string{"--sqlite", "job"}
	}
	jobs, err := copyMigrations(dir, packages)
	if err == nil {
		err = publish()
	}
	if err != nil {
		// Copy returns only files created by this invocation, even on failure.
		for _, file := range jobs {
			err = errors.Join(err, os.Remove(file))
		}
		return err
	}
	for _, file := range jobs {
		fmt.Println(file)
	}
	return nil
}
