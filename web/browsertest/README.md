# Run a Playwright script from a Go test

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
| `GRAIL_BROWSER_WS` | Address of a running Playwright server to share between tests |

A wrong path, a missing browser or a script error fails the test and prints the
script's output. A script has 90 seconds. Set `GRAIL_PLAYWRIGHT` in CI, or the
tests skip there too.

If the application serves WebSockets, shut them down too. `server.Close` leaves
them open and their channels would outlive the test's database. [Campfire](../../examples/campfire/web/browser_test.go)
does this in `runBrowser`.
