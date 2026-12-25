package main

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
)

func TestInstalledVersion(t *testing.T) {
	t.Parallel()
	version := "v0.0.0-20261215173336-aaf3bfd8fee3"
	info := debug.BuildInfo{Main: debug.Module{Path: frameworkModule, Version: version}}
	if installedVersion(&info) != version {
		t.Fatal("lost installed pseudo-version")
	}
	info.Settings = []debug.BuildSetting{{Key: "vcs", Value: "git"}}
	if installedVersion(&info) != "" {
		t.Fatal("pinned checkout revision")
	}
	info.Settings = nil
	info.Main.Replace = &debug.Module{Path: "../grail"}
	if installedVersion(&info) != "" {
		t.Fatal("pinned replaced dependency")
	}
	info.Main.Replace = nil
	info.Main.Version = "(devel)"
	if installedVersion(&info) != "" {
		t.Fatal("pinned development build")
	}
}

// Serve two synthetic releases from a file proxy. Keep the module cache
// private so these versions can never mask a real release on the host.
func releaseProxy(t *testing.T, root string, versions ...string) string {
	t.Helper()
	dir := filepath.Join(root, "proxy", frameworkModule, "@v")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(dir, 0700))
	proxy, err := os.OpenRoot(dir)
	must(err)
	defer testcases.Close(t, proxy)
	write := func(name string, b []byte) {
		t.Helper()
		must(proxy.WriteFile(name, b, 0600))
	}
	// Include new source files and embedded assets before they are staged.
	list := exec.CommandContext(t.Context(), "git", "ls-files", "-z", "--cached", "--others", "--exclude-standard",
		"--", "go.mod", "go.sum", "*.go", "*.sql", "*.tmpl", "web/browsertest/browser.mjs", "cmd/grail/javascript/*", "tools/testlog/*.txt", ":!examples")
	list.Dir = "../.."
	paths, err := list.Output()
	must(err)
	source, err := os.OpenRoot(list.Dir)
	must(err)
	defer testcases.Close(t, source)
	mod, err := source.ReadFile("go.mod")
	must(err)
	write("list", []byte(strings.Join(versions, "\n")+"\n"))
	for _, v := range versions {
		write(v+".mod", mod)
		write(v+".info", fmt.Appendf(nil, `{"Version":%q,"Time":"2026-01-01T00:00:00Z"}`, v))
		f, createErr := proxy.Create(v + ".zip")
		must(createErr)
		z := zip.NewWriter(f)
		for name := range strings.SplitSeq(strings.TrimSuffix(string(paths), "\x00"), "\x00") {
			data, entryErr := source.ReadFile(name)
			if os.IsNotExist(entryErr) {
				continue
			}
			must(entryErr)
			w, entryErr := z.Create(frameworkModule + "@" + v + "/" + name)
			must(entryErr)
			_, entryErr = w.Write(data)
			must(entryErr)
		}
		must(z.Close())
		must(f.Close())
	}
	cache, err := testcases.GoCommand(t.Context(), "env", "GOMODCACHE").Output()
	must(err)
	fileURL := func(path string) string { return (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String() }
	return fileURL(filepath.Join(root, "proxy")) + "," + fileURL(filepath.Join(strings.TrimSpace(string(cache)), "cache/download"))
}

// Building one shop at a time fills the Go build cache for later tests. From an
// empty cache, parallel builds compile the same packages and use 46% more CPU.
func TestReleasedShop(t *testing.T) {
	root := t.TempDir()
	proxy := releaseProxy(t, root, firstRelease, secondRelease)
	env := append(os.Environ(),
		"GOWORK=off", "GRAIL_ROOT=", "GRAIL_ENV=development", "GRAIL_SQLITE_PATH=",
		"GOPROXY="+proxy, "GOSUMDB=off", "GONOPROXY=none",
		"GOMODCACHE="+filepath.Join(root, "modules"), "GOFLAGS=-trimpath -modcacherw")
	run := testcases.Expect(t, 2)
	for _, backend := range []string{"sqlite", "postgres"} {
		run(backend, func(t *testing.T) {
			releasedShop(t, backend, env)
		})
	}
}

const firstRelease, secondRelease = "v0.0.0-rc.1", "v0.0.0-rc.2"

func shopCommand(t *testing.T, name string, args ...string) *exec.Cmd {
	t.Helper()
	switch name {
	case "go":
		return testcases.GoCommand(t.Context(), args...)
	case "bin/grail":
		return testcases.GrailCommand(t.Context(), args...)
	default:
		t.Fatalf("unknown shop command %q", name)
		return nil
	}
}

func releasedShop(t *testing.T, backend string, env []string) {
	root := t.TempDir()
	args := []string{"go", "run", frameworkModule + "/cmd/grail@" + firstRelease, "new"}
	if backend == "sqlite" {
		args = append(args, "--sqlite")
		env = append(env, "DATABASE_URL=invalid")
	} else {
		db := testdb.Postgres(t)
		conn := db.Config().ConnString()
		env = append(env, "DATABASE_URL="+conn, "GRAIL_APP_TEST_URL="+conn)
	}
	dir := root
	run := func(args ...string) string {
		t.Helper()
		cmd := shopCommand(t, args[0], args[1:]...)
		cmd.Dir, cmd.Env = dir, env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run(append(args, "--module", "example.com/shop", "shop")...)
	dir = filepath.Join(root, "shop")
	shop := sourceRoot(t, dir)
	checkVersion := func(v string) {
		t.Helper()
		if got := run("go", "list", "-m", "-f", "{{.Version}} {{if .Replace}}replaced{{end}}", frameworkModule); got != v {
			t.Fatalf("module %q, want %s", got, v)
		}
		if got := run("go", "list", "-f", "{{.Module.Version}}", frameworkModule+"/cmd/grail"); got != v {
			t.Fatalf("CLI version %q, want %s", got, v)
		}
	}
	checkVersion(firstRelease)
	// Check embedded files in every shipped package using the release's
	// own checksums. The shop only needs sums for packages it imports.
	source := run("go", "list", "-m", "-f", "{{.Dir}}", frameworkModule)
	run("go", "-C", source, "list", "-mod=readonly", "./...")
	run("bin/grail", "g", "scaffold", "Product", "name:string", "inventory_count:integer")
	run("bin/grail", "g", "install", "job")
	run("bin/grail", "db:prepare")
	const controller = "web/controllers/products/products_controller.go"
	src, err := shop.ReadFile(controller)
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(string(src), `c.Heading = "Products"`, `c.Heading = "Shop inventory"`, 1)
	if edited == string(src) {
		t.Fatal("missing product heading")
	}
	if err := shop.WriteFile(controller, []byte(edited), 0600); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"release_" + backend, "release_mail"} {
		probe, err := readSource("testdata", file+".go")
		if err != nil {
			t.Fatal(err)
		}
		if err := shop.WriteFile(file+"_test.go", probe, 0600); err != nil {
			t.Fatal(err)
		}
	}
	checkImports := func() {
		t.Helper()
		if got := run("go", "list", "-f", "{{.Imports}} {{.TestImports}} {{.XTestImports}}", "./..."); strings.Contains(got, frameworkModule+"/internal/") {
			t.Fatal(got)
		}
	}
	exercise := func(stage string) {
		t.Helper()
		checkImports()
		env = append(env, "SHOP_STAGE="+stage)
		out := run("go", "test", "-count=1", "-v", "./...")
		tests := []string{"TestProducts", "TestUpgrade"}
		if stage == "deliver" {
			tests = append(tests, "TestReviews")
		}
		for _, test := range tests {
			if !strings.Contains(out, "--- PASS: "+test+" (") || strings.Contains(out, "--- SKIP:") {
				t.Fatal(out)
			}
		}
	}
	exercise("enqueue")
	run("go", "get", frameworkModule+"@"+secondRelease)
	checkVersion(secondRelease)
	run("bin/grail", "g", "scaffold", "Review", "product:references", "body:text")
	run("bin/grail", "db:migrate")
	run("bin/grail", "db:generate", "--check")
	if backend == "sqlite" {
		if tasks := run("bin/grail", "jobs:recurring"); !strings.Contains(tasks, `"Key":"print.daily"`) || !strings.Contains(tasks, `"LastRun":"1970-01-01T00:00:00Z"`) || strings.Contains(tasks, "Tea") {
			t.Fatal(tasks)
		}
		if n := run("bin/grail", "jobs:dispatch", "shop.stocktake", "1"); n != "1" {
			t.Fatal("resume admission", n)
		}
		if n := run("bin/grail", "jobs:dispatch-all"); n != "0" {
			t.Fatal("duplicate admission", n)
		}
		run("bin/grail", "jobs:pause", "shop.print")
		if n := run("bin/grail", "jobs:clear-ready", "shop.print", "1"); n != "0" {
			t.Fatal(n)
		}
		page := run("bin/grail", "jobs:failures", "shop.print")
		var row struct {
			ID, LastError string
			Attempts      int
			Priority      int32
		}
		if err := json.Unmarshal([]byte(page), &row); err != nil || row.Attempts != 2 || row.Priority != -5 || row.LastError != "printer offline" || row.ID == "" || strings.Contains(page, "Tea") {
			t.Fatal(page, err)
		}
		if n := run("bin/grail", "jobs:retry", "shop.print", row.ID); n != "1" {
			t.Fatal(n)
		}
		if status := run("bin/grail", "jobs:status", "shop.print"); !strings.Contains(status, `"Paused":true`) || !strings.Contains(status, `"Ready":1`) {
			t.Fatal(status)
		}
		run("bin/grail", "jobs:resume", "shop.print")
		if n := run("bin/grail", "jobs:discard", "shop.print", row.ID); n != "0" {
			t.Fatal(n)
		}
	}
	exercise("deliver")

	// Repeat the public guide on the upgraded shop, which already has jobs.
	run("bin/grail", "g", "authentication")
	run("bin/grail", "db:prepare")
	run("go", "mod", "tidy", "-diff")
	checkShopBinaries(t, backend, run)
	tests := installGuide(t, dir, backend)
	checkVersion(secondRelease)
	if got, err := shop.ReadFile(controller); err != nil || string(got) != edited {
		t.Fatalf("upgrade changed the customized controller: %v", err)
	}
	checkImports()
	env = append(env, "SHOP_TEST_ADMIN_URL="+os.Getenv("GRAIL_TEST_URL"), "GRAIL_APP_TEST_URL=", "DATABASE_URL=invalid")
	out := run("go", "test", "-v", "-count=2", "-run", "^("+strings.Join(tests, "|")+")$", ".", "./web")
	if strings.Contains(out, "--- SKIP:") {
		t.Fatal(out)
	}
	for _, test := range tests {
		if strings.Count(out, "--- PASS: "+test+" (") != 2 {
			t.Fatalf("expected two passes of %s\n%s", test, out)
		}
	}
}

// Check what ships after authentication installs the password worker.
// Module requirements also include the dual-engine CLI and test helpers.
func checkShopBinaries(t *testing.T, backend string, run func(...string) string) {
	t.Helper()
	bin := t.TempDir()
	args := []string{"go", "build", "-o", bin}
	driver, excluded := "github.com/jackc/pgx/", "modernc.org/sqlite"
	if backend == "sqlite" {
		driver, excluded = excluded, driver
	}
	run(append(args, ".", "./cmd/...")...)
	files, err := os.ReadDir(bin)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"shop": true, "worker": true}
	for _, file := range files {
		info := run("go", "version", "-m", filepath.Join(bin, file.Name()))
		name := strings.TrimSuffix(file.Name(), ".exe")
		if want[name] && !strings.Contains(info, driver) {
			t.Errorf("%s is missing %s", file.Name(), driver)
		}
		delete(want, name)
		for _, mod := range []string{excluded, "golang.org/x/tools", "go.uber.org/goleak", "github.com/yuin/goldmark", "github.com/skip2/go-qrcode", "github.com/mayahiro/go-webp"} {
			if strings.Contains(info, mod) {
				t.Errorf("%s links %s", file.Name(), mod)
			}
		}
	}
	for name := range want {
		t.Errorf("missing command %s", name)
	}
}

// Compile the actual code blocks so a stale example fails the rehearsal.
func installGuide(t *testing.T, dir, backend string) []string {
	t.Helper()
	const guide = "../../testdb/README.md"
	if backend == "postgres" {
		// Follow the guide's separate-role setup. The request URL will be empty.
		root := sourceRoot(t, dir)
		const file = "internal/testapp/database.go"
		src, err := root.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		edited := strings.ReplaceAll(string(src), "GRAIL_APP_TEST_URL", "SHOP_TEST_ADMIN_URL")
		if err := root.WriteFile(file, []byte(edited), 0600); err != nil {
			t.Fatal(err)
		}
	}
	installExample(t, guide, "Delivery and sign-in", filepath.Join(dir, "web", "reset_delivery_test.go"))
	tests := []string{"TestResetDelivery"}
	if backend == "sqlite" {
		installExample(t, guide, "Count SQLite calls", filepath.Join(dir, "web", "queries_test.go"))
		installExample(t, guide, "Check a SQLite query plan", filepath.Join(dir, "plan_test.go"))
		tests = append(tests, "TestUserCount", "TestProductPagePlan")
	}
	return tests
}

func installExample(t *testing.T, source, heading, dest string) {
	t.Helper()
	code := guideBlock(t, source, heading, "go")
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, []byte(code+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
}

func guideBlock(t *testing.T, source, heading, language string) string {
	t.Helper()
	guide, err := readSource(filepath.Dir(source), filepath.Base(source))
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(guide), "## "+heading+"\n")
	section, _, _ = strings.Cut(section, "\n## ")
	_, code, start := strings.Cut(section, "```"+language+"\n")
	code, _, end := strings.Cut(code, "\n```")
	if !ok || !start || !end {
		t.Fatalf("missing %s example under %s", language, heading)
	}
	return code
}
