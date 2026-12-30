# Test an application in a browser

There are two ways. For an application, run `grail generate browser` and write
Playwright tests. For one page inside a Go test, [run a script](#run-a-script-from-a-go-test).

## Test the whole application

```sh
bin/grail generate browser
npm --prefix browser install
npm --prefix browser exec playwright install chromium
bin/browser
```

Each Playwright test gets the real web and worker with a database of its own, signed in
as a customer. Tests can run at once and change what they like. This one goes in
`browser/account.spec.ts`:

```ts
import { expect, test } from "./app"

test("a customer sees their account", async ({ page }) => {
  await page.goto("/session")
  await expect(page.getByText("Signed in as customer@example.org")).toBeVisible()
})
```

Arguments go to Playwright, as in `bin/browser account --headed` or
`bin/browser -g "sees their" --repeat-each=20`. `go test ./...` skips these tests.
PostgreSQL applications need `GRAIL_APP_TEST_URL`, as their other tests do.

A test also fails if a script throws or writes an error to the console, the application
answers with a 5xx, or a file doesn't arrive. Stimulus catches the errors of its
controllers, so they only show in the console. If a problem is expected, say so with
`test.use({ allowed: [/404 .*\/previews\//] })`, or `/console: .*quota/` for the console. When a test fails, Playwright attaches
the logs of the web and the worker, a screenshot and a trace. If the application itself
stops or can't start, its log is at the end of the output.

| To | Change |
| --- | --- |
| Add records for every test | `seed` in `browser/browser_test.go`. It runs once and each test gets a copy. |
| Give a test an ID or a second session | Return it from `seed`. It arrives as `app.values`. For a value of one test, add it to a clone of the map in `suite.Run`. |
| Visit as a guest | `test.use({ signedIn: false })` |
| Read mail that the worker sent | `app.mail` is its folder. |
| Set a variable or replace a service | `Env`. The application sees nothing else from your machine except `PATH`. |
| Prepare files on disk | `Dir` is the folder the programs run in. |
| Change what counts as a failure | `browser/app.ts`, which is yours |

The web listens on `http://localhost`, where browsers allow passkeys and service
workers. Links in mail need HTTPS, so open their path rather than the whole address.

Ctrl-C stops everything and drops the databases. It waits for a `seed` that is running. If you kill `go test` in another way,
the programs it started can keep running.

## Run a script from a Go test

Import `github.com/mbriggs/grail/web/browsertest` to run a script against your
application. The test sets up the database and server in Go. The script drives
the page.

```go
func TestCheckout(t *testing.T) {
    server := httptest.NewServer(handler)
    defer server.Close()
    browsertest.Run(t, "testdata/checkout.mjs", server.URL)
}
```

```js
const {launchBrowser} = await import(process.env.GRAIL_BROWSER_MODULE)
const browser = await launchBrowser()
try {
  const page = await browser.newPage()
  await page.goto(process.argv[2])
  await page.getByRole("button", {name: "Buy"}).click()
  await page.getByText("Thank you").waitFor()
} finally {
  await browser.close()
}
```

Install Playwright outside your Go module and say where it is.

```sh
npm install --prefix /tmp/browser playwright-core
npx --prefix /tmp/browser playwright-core install chromium
GRAIL_PLAYWRIGHT=/tmp/browser/node_modules/playwright-core \
  GRAIL_BROWSER_CHANNEL=chromium go test ./web
```

| Variable | Meaning |
| --- | --- |
| `GRAIL_PLAYWRIGHT` | Directory of the `playwright-core` package. The test is skipped without it. |
| `GRAIL_BROWSER_ENGINE` | `chromium` (the default), `firefox` or `webkit` |
| `GRAIL_BROWSER_CHANNEL` | Which Chromium to launch. Defaults to your installed Chrome. |

A wrong path, a missing browser or a script error fails the test and prints the
script's output. A script has 90 seconds. Set `GRAIL_PLAYWRIGHT` in CI, or the
tests skip there too.

If the application serves WebSockets, shut them down too. `server.Close` leaves
them open and their channels would outlive the test's database. [Campfire](../../examples/campfire/web/browser_test.go)
does this in `runBrowser`.
