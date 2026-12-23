package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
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
	original, err := bare.render("worker")
	if err != nil {
		return err
	}
	if !bytes.Equal(src, original) {
		return errors.New("authentication needs the generated cmd/worker/main.go; move application polls to cmd/worker/queues.go")
	}
	if _, err = readSource(c.path("."), workerQueues); err != nil {
		return err
	}
	after, err := r.render("worker")
	if err != nil {
		return err
	}
	update.edits = append(update.edits, sourceEdit{path: workerMain, before: src, after: after})
	return nil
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
