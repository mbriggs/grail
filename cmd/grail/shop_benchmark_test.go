//go:build editloop && (darwin || linux)

package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
)

// BenchmarkShopEdit measures one changed validation message through the
// generated request test. Keep the other 39 CRUD resources registered.
func BenchmarkShopEdit(b *testing.B) {
	for _, engine := range []string{"sqlite", "postgres"} {
		b.Run(engine, func(b *testing.B) {
			app := editShop(b, engine)
			files, err := os.OpenRoot(app.dir)
			if err != nil {
				b.Fatal(err)
			}
			defer func() {
				if err := files.Close(); err != nil {
					b.Error(err)
				}
			}()
			src := editShopTest(b, files)
			runShopEdit(b, app, files, src) // compile, migrate and exercise the warm-up
			var times []time.Duration
			var peak int64
			for b.Loop() {
				start := time.Now()
				rss := runShopEdit(b, app, files, src)
				times = append(times, time.Since(start))
				peak = max(peak, rss)
			}
			b.Logf("warm edits %v", times)
			slices.Sort(times)
			median := times[len(times)/2]
			if len(times)%2 == 0 {
				median = (median + times[len(times)/2-1]) / 2
			}
			b.ReportMetric(float64(median)/float64(time.Millisecond), "median-ms/edit")
			b.ReportMetric(float64(peak)/1e6, "peak-MB")
		})
	}
}

func editShop(b *testing.B, engine string) cli {
	b.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		b.Fatal(err)
	}
	// A stable path keeps rebuilt dependencies in the same cache entries.
	const work = "testdata/editshop"
	if err := os.Mkdir(work, 0700); err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err := os.RemoveAll(work); err != nil {
			b.Error(err)
		}
	})
	app := cli{dir: filepath.Join(root, "cmd/grail", work, "shop"), env: map[string]string{
		"GRAIL_ROOT": root, "GOWORK": "off", "GRAIL_ENV": "development", "GRAIL_SQLITE_PATH": "", "DATABASE_URL": "",
	}}
	args := []string{"new", "--source", root, "--module", "example.org/warehouse", "--compact"}
	if engine == "sqlite" {
		args = append(args, "--sqlite")
	} else {
		dsn := testdb.Postgres(b).Config().ConnString()
		app.env["DATABASE_URL"], app.env["GRAIL_APP_TEST_URL"] = dsn, dsn
	}
	if err := run(b.Context(), append(args, app.dir)); err != nil {
		b.Fatal(err)
	}
	grail := func(args ...string) {
		b.Helper()
		cmd := testcases.GrailCommand(b.Context(), args...)
		cmd.Dir, cmd.Env = app.dir, app.environ()
		if out, err := cmd.CombinedOutput(); err != nil {
			b.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	for n := range 40 {
		name := fmt.Sprintf("Stock%dItem", n)
		if n == 0 {
			name = "Product"
		}
		// Vary field types so the compiler sees forty distinct row shapes.
		args := []string{"g", "scaffold", name}
		for bit, field := range [][2]string{
			{"name:string", "code:integer"}, {"count:integer", "category:string"},
			{"sku:string", "weight:float"}, {"available:boolean", "listed_on:date"},
			{"delivery_on:date", "tax_basis:integer"}, {"notes:text", "barcode:bigint"},
		} {
			args = append(args, field[(n>>bit)&1])
		}
		grail(append(args, "lock_version:integer")...)
	}
	grail("db:prepare")
	return app
}

const editInput = "domain/inputs/product.go"

func editShopTest(b *testing.B, files *os.Root) []byte {
	b.Helper()
	const test = "web/products_test.go"
	src, err := files.ReadFile(test)
	if err != nil {
		b.Fatal(err)
	}
	const reject = "post(base, url.Values{}, 422)"
	if bytes.Count(src, []byte(reject)) != 1 {
		b.Fatal("cannot find the scaffold's invalid submission")
	}
	src = bytes.Replace(src, []byte("import ("), []byte("import (\n\t\"os\""), 1)
	src = bytes.Replace(src, []byte(reject), []byte(`webtest.AssertText(t, `+reject+`, os.Getenv("EXPECTED_MESSAGE"))`), 1)
	if writeErr := files.WriteFile(test, src, 0600); writeErr != nil {
		b.Fatal(writeErr)
	}
	model, err := files.ReadFile(editInput)
	if err != nil {
		b.Fatal(err)
	}
	return model
}

func runShopEdit(b *testing.B, app cli, files *os.Root, model []byte) int64 {
	b.Helper()
	message := fmt.Sprintf("Product name required %d", time.Now().UnixNano())
	src := bytes.Replace(model, []byte("Name is required."), []byte(message), 1)
	if err := files.WriteFile(editInput, src, 0600); err != nil {
		b.Fatal(err)
	}
	cmd := testcases.GoCommand(b.Context(), "test", "-count=1", "-p", "1", "-v", "-run", "^TestProducts$", "./web")
	cmd.Dir, cmd.Env = app.dir, append(app.environ(), "EXPECTED_MESSAGE="+message)
	out, err := cmd.CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte("--- PASS: TestProducts ")) {
		b.Fatalf("request test: %v\n%s", err, out)
	}
	// Maxrss is the largest child process, in bytes on macOS and KiB on Linux.
	rss := cmd.ProcessState.SysUsage().(*syscall.Rusage).Maxrss
	if runtime.GOOS == "linux" {
		rss *= 1024
	}
	return rss
}
