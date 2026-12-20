package main

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPreviewServer(t *testing.T) {
	if os.Getenv("GRAIL_TEST_PREVIEW") == "1" {
		main()
		return
	}
	t.Run("restock envelope", func(t *testing.T) {
		t.Chdir("../..")
		restock := previews()["restock"]
		if restock == nil {
			t.Fatal("missing restock preview")
		}
		msg, err := restock()
		if err != nil {
			t.Fatal(err)
		}
		data, err := msg.Encode(time.Now())
		if err != nil || !strings.Contains(string(data), "List-Unsubscribe: <mailto:stop+preview@example.org>") {
			t.Fatal("missing restock unsubscribe address", err)
		}
	})
	t.Setenv("GRAIL_TEST_PREVIEW", "1")
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	//nolint:gosec // Run only this test executable.
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestPreviewServer$")
	cmd.Dir = t.TempDir()
	dir := filepath.Join(cmd.Dir, "inventory/restock_mailer")
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.CopyFS(dir, os.DirFS("../../inventory/restock_mailer")); err != nil {
		t.Fatal(err)
	}
	logs, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	logsReader := bufio.NewReader(logs)
	line, err := logsReader.ReadString('\n')
	_, addr, ok := strings.Cut(line, "Mail previews at ")
	if err != nil || !ok {
		t.Fatal(line, err)
	}
	get := func(query string, want int, contains string) {
		t.Helper()
		req, reqErr := http.NewRequestWithContext(ctx, "GET", strings.TrimSpace(addr)+query, nil)
		if reqErr != nil {
			t.Fatal(reqErr)
		}
		res, doErr := http.DefaultClient.Do(req)
		if doErr != nil {
			t.Fatal(doErr)
		}
		data, readErr := io.ReadAll(res.Body)
		if closeErr := res.Body.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		if readErr != nil || res.StatusCode != want || !strings.Contains(string(data), contains) {
			t.Fatal(res.StatusCode, string(data), readErr)
		}
	}
	get("", 200, "?message=restock")
	get("?message=restock&part=headers", 200, "List-Unsubscribe: <mailto:stop+preview@example.org>")
	const plain = "?message=restock&part=text/plain"
	get(plain, 200, "Tea & coffee is back in stock.")
	edit := func(text string) {
		t.Helper()
		if writeErr := os.WriteFile(filepath.Join(dir, "available.text.grail"), []byte(text), 0600); writeErr != nil {
			t.Fatal(writeErr)
		}
	}
	edit("{{ data.BrokenPreview }}")
	get(plain, 500, "server log")
	if hint, logErr := logsReader.ReadString('\n'); logErr != nil || !strings.Contains(hint, "BrokenPreview") {
		t.Fatal(hint, logErr)
	}
	edit("Ready again: {{ data.Name }}")
	get(plain, 200, "Ready again: Tea & coffee")
}
