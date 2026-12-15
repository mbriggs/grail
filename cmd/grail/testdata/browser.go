package web_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func checkBrowser(t *testing.T, handler http.Handler, file string) {
	server := httptest.NewServer(handler)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	script := filepath.Join(os.Getenv("GRAIL_ROOT"), "cmd/grail/testdata/scaffold.mjs")
	if out, err := exec.CommandContext(ctx, "node", script, server.URL).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
