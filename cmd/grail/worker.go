package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path"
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
	if err := refuseExisting(root, slices.Collect(maps.Keys(files))); err != nil {
		return err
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
	version, err := generatedWorker(resource{Module: r.Module, SQLite: r.SQLite}, src)
	if err != nil {
		return err
	}
	polls, err := readSource(c.path("."), workerQueues)
	if err != nil {
		return err
	}
	if version == "worker_before_mail" {
		passed, mailErr := acceptMail(polls)
		if mailErr != nil {
			return mailErr
		}
		update.edits = append(update.edits, sourceEdit{path: workerQueues, before: polls, after: passed})
		// Its queues return a job.Worker, as in the version after it.
		version = "worker_before_runtime"
	}
	after, err := r.render(version)
	if err != nil {
		return err
	}
	update.edits = append(update.edits, sourceEdit{path: workerMain, before: src, after: after})
	return nil
}

// generatedWorker returns the template that src came from.
func generatedWorker(bare resource, src []byte) (string, error) {
	for _, version := range []string{"worker", "worker_before_guard", "worker_before_recipients", "worker_before_close", "worker_before_runtime", "worker_before_mail"} {
		rendered, err := bare.render(version)
		if err != nil {
			return "", err
		}
		if bytes.Equal(src, rendered) {
			return version, nil
		}
	}
	return "", errors.New("authentication needs the generated cmd/worker/main.go; move application polls to cmd/worker/queues.go")
}

var errQueues = errors.New("change queues in cmd/worker/queues.go to accept (db record.DB, mail *mailer.Delivery) and return a job.Runtime, and cmd/worker/main.go to match a new application")

// acceptMail lets an earlier queues.go receive the mail delivery that main.go now
// passes to it, and leaves the application's polls alone.
func acceptMail(polls []byte) ([]byte, error) {
	files := token.NewFileSet()
	file, err := parser.ParseFile(files, workerQueues, polls, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	at := func(pos token.Pos) int { return files.PositionFor(pos, false).Offset }
	addition, imported, ok := mailImport(file)
	params := queueParams(file)
	if !ok || params == nil || string(polls[at(params.Pos()):at(params.End())]) != "(db record.DB)" {
		return nil, errQueues
	}
	name := "mail"
	ast.Inspect(file, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && id.Name == name {
			name = "_" // The application already uses that name.
		}
		return true
	})
	// The function comes after the imports, so edit it first.
	src := slices.Insert(bytes.Clone(polls), at(params.Closing), []byte(", "+name+" *mailer.Delivery")...)
	if !imported {
		src = slices.Insert(src, at(addition), []byte("\n\t"+mailerImport)...)
	}
	return format.Source(src)
}

const mailerImport = `"github.com/mbriggs/grail/mailer"`

// mailImport finds where the mailer import goes, or reports that it is there. It
// fails if the file gives that package or name another meaning.
func mailImport(file *ast.File) (after token.Pos, imported, ok bool) {
	for _, spec := range file.Imports {
		name := strings.Trim(path.Base(spec.Path.Value), `"`)
		if spec.Name != nil {
			name = spec.Name.Name
		}
		switch {
		case spec.Path.Value == mailerImport && name == "mailer":
			imported = true
		case spec.Path.Value == mailerImport || name == "mailer":
			return 0, false, false
		case spec.Path.Value == `"github.com/mbriggs/grail/job"`:
			after = spec.End()
		}
	}
	return after, imported, imported || after.IsValid()
}

func queueParams(file *ast.File) *ast.FieldList {
	for _, decl := range file.Decls {
		if f, ok := decl.(*ast.FuncDecl); ok && f.Recv == nil && f.Name.Name == "queues" {
			return f.Type.Params
		}
	}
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
