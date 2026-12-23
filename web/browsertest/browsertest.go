// Package browsertest runs an application's Playwright scripts from Go tests.
package browsertest

import (
	"context"
	_ "embed"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

//go:embed browser.mjs
var module []byte

// Playwright gives up on a page after 30 seconds and reports what it was
// waiting for. Leave time for that report.
const patience = 90 * time.Second

// Run runs a script with Node and fails the test with the script's output if it
// exits with an error. Start the application first with httptest.NewServer and
// pass its URL as an argument. The script loads the browser from a module that
// Run supplies.
//
//	const {launchBrowser} = await import(process.env.GRAIL_BROWSER_MODULE)
//	const browser = await launchBrowser()
//
// Set GRAIL_PLAYWRIGHT to the directory of an installed playwright-core package.
// Without it the test is skipped. A wrong path or a missing Node or browser
// fails the test. Run installs nothing. The script must close its browser.
func Run(t testing.TB, script string, args ...string) {
	t.Helper()
	const variable = "GRAIL_PLAYWRIGHT"
	if os.Getenv(variable) == "" {
		t.Attr("grail.missing", variable)
		t.Skip("set GRAIL_PLAYWRIGHT to run this test in a browser")
	}
	t.Attr("grail.reference", variable)
	if out, err := run(t.Context(), t.TempDir(), script, args); err != nil {
		t.Fatalf("browsertest: %s: %v\n%s", script, err, out)
	}
}

func run(ctx context.Context, dir, script string, args []string) ([]byte, error) {
	path := filepath.Join(dir, "browser.mjs")
	if err := os.WriteFile(path, module, 0600); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	// #nosec G204 -- A test chooses its own script.
	cmd := exec.CommandContext(ctx, "node", append([]string{script}, args...)...)
	cmd.Env = append(os.Environ(), "GRAIL_BROWSER_MODULE="+fileURL(path))
	// A browser process can hold the output open after Node has exited.
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.CombinedOutput() //nolint:forbidigo // Nothing parses it. A failure shows both streams in order.
	if err != nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	return out, err
}

func fileURL(path string) string {
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path // Windows paths start with a drive letter.
	}
	return "file://" + (&url.URL{Path: path}).EscapedPath()
}
