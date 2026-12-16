package web_test

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/once/web"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/testdb"
)

func TestBrowserCampfire(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(app)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	defer app.Sockets.Shutdown(ctx)
	cmd := exec.CommandContext(ctx, "node", "testdata/room.mjs", server.URL)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
