package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Each edit is one that the owner of a generated shop would make.
var loadEdits = []struct{ file, old, new string }{
	{"web/streams/streams.go", "*turbo.Streams[int64]\n", "*turbo.Streams[int64]\nProducts, Notices turbo.Stream[int64]\n"},
	{"web/streams/streams.go", "return s, nil", `if s.Products, err = live.Public[int64]("products"); err != nil {
	return nil, err
}
s.Notices, err = live.Private("notices", func(_ context.Context, user, seller int64) (bool, error) { return user == seller, nil })
return s, err`},
	{"web/controllers/products/products_controller.go", "type ProductsController", "const priceView web.View[helper.Base, domain.Product] = \"products/_price\"\n\ntype ProductsController"},
	{"web/controllers/products/products_controller.go", `"github.com/mbriggs/grail/record"`, "\"github.com/mbriggs/grail/helper\"\n\"github.com/mbriggs/grail/record\""},
	{"web/controllers/products/products_controller.go", "c.LoadViews(", "c.LoadViews(priceView, "},
	{"web/controllers/products/products_controller.go", "ID.Asc()).All(", "ID.Desc()).Limit(50).All("},
	{"web/controllers/products/products_controller.go", "in.Save(ctx, c.DB, id, version)", `record.Transaction(ctx, c.DB, func(tx record.Tx) (domain.Product, error) {
	row, err := in.Save(ctx, tx, id, version)
	if err != nil {
		return row, err
	}
	if id == 0 {
		return row, product.Listings.Enqueue(ctx, tx, product.Listing{Product: row.ID, Seller: c.UserID})
	}
	return row, c.Streams.Products.For(row.ID).Update(ctx, tx, c, "price", priceView, row)
})`},
	{"web/views/products/index.html.grail", "<ul>", "{{ TurboStreamFrom(view.Streams.Notices.For(view.UserID)) }}\n<ul id=\"notices\"></ul>\n<ul>"},
	{"web/views/products/show.html.grail", "<dl>", "{{ TurboStreamFrom(view.Streams.Products.For(data.ID)) }}\n<dl>"},
	{"web/views/products/show.html.grail", "<dd>{{ data.Price }}</dd>", "<dd id=\"price\">{% render \"products/price\", data %}</dd>"},
	{"web/routes.go", "app := application(db)", "mux.HandleFunc(\"GET /report\", report(db))\n\tapp := application(db)"},
}

// load runs a generated shop on Linux, on two processors and 1 GB of memory, and fails if
// it's slower than the limits in tools/verify/load/results.go.
func load(r runner) error {
	// OrbStack and Docker Desktop share this folder with their containers.
	if err := r.run(container(), "build", "-t", "grail-linux:local", "--build-arg=GO="+strings.TrimPrefix(runtime.Version(), "go"), "tools/verify/linux"); err != nil {
		return err
	}
	var failures []error
	for _, engine := range []string{"sqlite", "postgres"} {
		failures = append(failures, r.loadEngine(engine))
	}
	return errors.Join(failures...)
}

func (r runner) loadEngine(engine string) error {
	programs, err := r.loadShop(engine)
	if err != nil {
		return err
	}
	id := "grail-load-" + rand.Text()
	env := []string{"ENGINE=" + engine, "GRAIL_ENV=production", "GRAIL_ADDR=127.0.0.1:3000", "GRAIL_ALLOWED_HOSTS=shop.example",
		"GRAIL_TRUSTED_PROXIES=127.0.0.1/32", "SECRET_KEY_BASE=" + rand.Text() + rand.Text()}
	args := []string{"run", "-d", "--name=" + id, "--init", "--network=none", "--cpus=2", "--memory=1g", "--memory-swap=1g", "--shm-size=256m", "-v", "/cache", "-v", programs + ":/shop:ro"}
	for _, e := range env {
		args = append(args, "-e", e)
	}
	if err = r.run(container(), append(args, "grail-linux:local", "bash", "/shop/serve.sh")...); err != nil {
		return err
	}
	// The client shares the server's network and can see its processes, but has processors
	// and memory of its own.
	duration := time.Duration(r.times) * 5 * time.Minute
	_, _ = fmt.Fprintln(r.out, engine)
	client := r.command(container(), "run", "--rm", "--init", "--network=container:"+id, "--pid=container:"+id, "--volumes-from="+id+":ro", "--cpus=4",
		"grail-linux:local", "/shop/load", "-for="+duration.String())
	client.Stdout = io.MultiWriter(r.out, r.log)
	err = client.Run()
	usage := r.run(container(), "exec", id, "sh", "-c", "cat /sys/fs/cgroup/cpu.stat /sys/fs/cgroup/memory.peak /sys/fs/cgroup/memory.stat || true") // Only to explain a result.
	if err != nil {
		err = fmt.Errorf("%s: %w", engine, err)
	}
	return errors.Join(err, usage, r.discard(id, err))
}

// loadShop builds the shop for Linux and returns the folder with its programs.
func (r runner) loadShop(engine string) (string, error) {
	root, err := os.Getwd()
	if err != nil {
		return "", err
	}
	app, programs := filepath.Join(r.tmp, "shop-"+engine), filepath.Join(r.tmp, "load-"+engine)
	r = r.with("GOWORK=off", "GRAIL_ROOT="+root, "GRAIL_ENV=development", "GRAIL_SQLITE_PATH=", "DATABASE_URL=", "GRAIL_APP_TEST_URL=")
	create := []string{"run", "./cmd/grail", "new", "--source", root, "--module", "example.org/shop"}
	if engine == "sqlite" {
		create = append(create, "--sqlite")
		r = r.with("GRAIL_SQLITE_PATH=db/development.sqlite3")
	} else {
		if err := r.run("psql", "-X", "-h", r.tmp, "-U", "grail", "postgres", "-c", "CREATE DATABASE load"); err != nil {
			return "", err
		}
		r = r.with("DATABASE_URL=postgres://grail@/load?host=" + r.tmp + "&sslmode=disable")
	}
	if err := r.run("go", append(create, app)...); err != nil {
		return "", err
	}
	shop := r.in(app)
	for _, command := range []string{"g scaffold Product name:string price:integer stock:integer listed:boolean lock_version:integer",
		"g authentication", "g live", "db:prepare"} {
		if err := shop.run("./bin/grail", strings.Fields(command)...); err != nil {
			return "", err
		}
	}
	if err := editShop(app, engine); err != nil {
		return "", err
	}
	build := r.with("GOOS=linux", "CGO_ENABLED=0")
	for name, pkg := range map[string]string{"web": ".", "worker": "./cmd/worker", "migrate": "./cmd/migrate", "seed": "./cmd/seed"} {
		if err := build.in(app).run("go", "build", "-trimpath", "-o", filepath.Join(programs, name), pkg); err != nil {
			return "", err
		}
	}
	if err := build.run("go", "build", "-o", filepath.Join(programs, "load"), "./tools/verify/testdata/loadclient"); err != nil {
		return "", err
	}
	return programs, r.run("cp", "tools/verify/load/serve.sh", programs)
}

func editShop(app, engine string) error {
	if err := os.Remove(filepath.Join(app, "cmd/worker/queues.go")); err != nil {
		return err
	}
	if err := os.CopyFS(app, os.DirFS("tools/verify/testdata/load")); err != nil {
		return err
	}
	edits := loadEdits
	if engine == "sqlite" { // A transaction would wait for the writers.
		edits = append(edits[:len(edits):len(edits)], []struct{ file, old, new string }{
			{"web/report.go", "record.Transaction(r.Context(), db, func(db record.Tx)", "sqlite.Snapshot(r.Context(), db, func(db record.DB)"},
			{"web/report.go", `"github.com/mbriggs/grail/record"`, "\"github.com/mbriggs/grail/record\"\n\t\"github.com/mbriggs/grail/record/sqlite\""},
		}...)
	}
	return applyEdits(app, edits)
}

// applyEdits fails if the generator no longer writes what an edit replaces.
func applyEdits(app string, edits []struct{ file, old, new string }) error {
	for _, edit := range edits {
		path := filepath.Join(app, edit.file)
		src, err := os.ReadFile(path) //nolint:gosec // The shop this run just generated.
		if err != nil {
			return err
		}
		if strings.Count(string(src), edit.old) != 1 {
			return fmt.Errorf("the load test can't edit %s, which has to contain %q once", edit.file, edit.old)
		}
		if err := os.WriteFile(path, []byte(strings.Replace(string(src), edit.old, edit.new, 1)), 0600); err != nil { //nolint:gosec // As above.
			return err
		}
	}
	return nil
}
