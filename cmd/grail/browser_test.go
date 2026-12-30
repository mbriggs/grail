package main

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	testdb "github.com/mbriggs/grail/internal/testdb"
)

// Its first test needs the worker. The others make the mistakes that a suite must catch.
const shopSpec = `import { readdirSync, readFileSync } from "node:fs"
import { join } from "node:path"
import { expect, test } from "./app"

test("works: a reset link arrives by mail", async ({ page, app }) => {
  await page.goto("/passwords/new")
  await page.getByRole("textbox").fill("customer@example.org")
  await page.getByRole("button", { name: "Send reset link" }).click()
  await expect.poll(() => readdirSync(app.mail).filter((name) => name.endsWith(".eml")).length).toBe(1)
  expect(readFileSync(join(app.mail, readdirSync(app.mail)[0]), "utf8")).toContain("https://shop.example.org/")
})

test("works: a page previews mail in a sandboxed frame", async ({ page }) => {
  await page.goto("/session")
  await page.route("**/letter", (route) => route.fulfill({ contentType: "text/html", body: "<p>dear" }))
  await page.evaluate(() => { document.body.insertAdjacentHTML("beforeend", '<iframe sandbox srcdoc="<p>hi"></iframe><iframe id="letter" sandbox src="/letter"></iframe>') })
  await expect(page.frameLocator("iframe[srcdoc]").getByText("hi")).toBeVisible()
  await expect(page.frameLocator("#letter").getByText("dear")).toBeVisible()
})

test("breaks: a page misses a file", async ({ page }) => {
  await page.goto("/session")
  await page.evaluate(() => fetch("/missing.js"))
})

test("breaks: a script throws", async ({ page }) => {
  await page.goto("/session")
  const thrown = page.waitForEvent("pageerror")
  await page.evaluate(() => { setTimeout(() => { throw new Error("planted") }) })
  await thrown
})

test("breaks: a script reports an error", async ({ page }) => {
  await page.goto("/session")
  await page.evaluate(() => console.error("Failed to register controller", new Error("no such export")))
})

test.describe("breaks:", () => {
  test.use({ bypassCSP: true }) // The page allows no scripts.
  test("a controller is refused", async ({ page }) => {
    await page.goto("/session")
    await page.route("**/menu.js", (route) => route.fulfill({ status: 403 }))
    await page.evaluate(() => import("/menu.js").catch((error) => console.error("Failed to register controller", error)))
  })
})

test("breaks: a file never arrives", async ({ page }) => {
  await page.goto("/session")
  await page.route("**/slow.js", (route) => route.abort("connectionreset"))
  await page.evaluate(() => fetch("/slow.js").catch(() => {}))
})

test.describe("works:", () => {
  test.use({ allowed: [/404 .*missing/] })
  test("a test allows a missing file", async ({ page }) => {
    await page.goto("/session")
    await page.evaluate(() => fetch("/missing.js"))
  })
})
`

// browserShop has a worker and accounts, and the Playwright that this machine tests with.
func browserShop(t *testing.T, playwright string, lite ...string) generatedShop {
	t.Helper()
	shop := newGeneratedShop(t)
	if len(lite) == 0 {
		dsn := testdb.Postgres(t).Config().ConnString()
		shop.app.dir = t.TempDir()
		shop.app.env["GRAIL_SQLITE_PATH"], shop.app.env["DATABASE_URL"], shop.app.env["GRAIL_APP_TEST_URL"] = "", dsn, dsn
		root := sourceRoot(t, shop.app.dir)
		if err := writeGoMod(root, "example.org/shop", "../.."); err != nil {
			t.Fatal(err)
		}
		if err := writeSkeleton(root, resource{Module: "example.org/shop"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"worker", "authentication", "browser"} {
		shop.generate(append([]string{"g", name}, lite...)...)
	}
	shop.generate("db:prepare")
	if err := os.Symlink(filepath.Dir(playwright), shop.app.path("browser/node_modules")); err != nil {
		t.Fatal(err)
	}
	shop.write("browser/shop.spec.ts", shopSpec)
	return shop
}

func TestBrowserSuite(t *testing.T) {
	playwright := os.Getenv("GRAIL_PLAYWRIGHT")
	if playwright == "" {
		t.Attr("grail.missing", "GRAIL_PLAYWRIGHT")
		t.Skip("set GRAIL_PLAYWRIGHT to run a generated application's browser tests")
	}
	for engine, lite := range map[string][]string{"sqlite": {"--sqlite"}, "postgres": nil} {
		t.Run(engine, func(t *testing.T) {
			t.Parallel()
			shop := browserShop(t, playwright, lite...)
			if out := shop.run(browserLauncher, "-g", "works|account|signs in"); !strings.Contains(out, "5 passed") {
				t.Fatal(out)
			}
			out, err := shop.command(browserLauncher, "-g", "breaks")
			if err == nil || !strings.Contains(out, "5 failed") || !strings.Contains(out, "/missing.js") || !strings.Contains(out, `"403 http`) || !strings.Contains(out, "planted") || !strings.Contains(out, "console: Failed to register controller") ||
				!strings.Contains(out, "ERR_CONNECTION") || !strings.Contains(out, "web.log") {
				t.Fatalf("missed a broken page: %v\n%s", err, out)
			}
		})
	}
}

func TestBrowserSuiteGeneration(t *testing.T) {
	t.Parallel()
	shop := newGeneratedShop(t)
	// An application without accounts or a worker still gets a test that runs.
	shop.generate("g", "browser", "--sqlite")
	if src := shop.read("browser/browser_test.go"); strings.Contains(src, "Worker:") || strings.Contains(src, "SignIn") {
		t.Error("named what the application lacks", src)
	}
	info, err := os.Stat(shop.app.path(browserLauncher))
	if err != nil || info.Mode()&0111 == 0 {
		t.Error("the launcher can't run", info, err)
	}
	if out := shop.run("go", "test", "-v", "./browser"); !strings.Contains(out, "run bin/browser") {
		t.Error("go test ./... would open browsers", out)
	}
	shop.run("go", "vet", "./browser")
	for want, args := range map[string][]string{"refusing to overwrite": {"g", "browser", "--sqlite"}, "usage": {"g", "browser", "extra"}} {
		if out, err := shop.grail(args...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v\n%s", args, err, out)
		}
	}
}

// The application's Playwright must match the version that these tests ran with.
func TestBrowserSuiteVersion(t *testing.T) {
	playwright := os.Getenv("GRAIL_PLAYWRIGHT")
	if playwright == "" {
		t.Attr("grail.missing", "GRAIL_PLAYWRIGHT")
		t.Skip("set GRAIL_PLAYWRIGHT to compare its version")
	}
	installed, err := sourceRoot(t, playwright).ReadFile("package.json")
	if err != nil {
		t.Fatal(err)
	}
	given, err := browserFiles.ReadFile("browser/package.json")
	if err != nil {
		t.Fatal(err)
	}
	var have struct{ Version string }
	var want struct {
		DevDependencies map[string]string `json:"devDependencies"`
	}
	if err := json.Unmarshal(installed, &have, json.MatchCaseInsensitiveNames(true)); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(given, &want); err != nil {
		t.Fatal(err)
	}
	if have.Version != want.DevDependencies["@playwright/test"] {
		t.Errorf("applications get %v and these tests run %s", want.DevDependencies, have.Version)
	}
}
