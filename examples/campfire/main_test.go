package main

import (
	"bufio"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/db"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestMain(m *testing.M) { os.Exit(testcases.Run(m, nil)) }

// Exercise the actual signal handler and development view loader. Only the
// child process sees the temporary templates and receives SIGTERM.
func TestServerLifecycle(t *testing.T) {
	if os.Getenv("GRAIL_CAMPFIRE_SERVER_CHILD") == "1" {
		main()
		return
	}
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "web/views"), os.DirFS("web/views")); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(dir, "test.sqlite3")
	runner := migrate.Runner{SQLitePath: db, Sources: []fs.FS{database.Migrations}}
	if err := runner.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Run("failed setup releases the database and checkpointer", func(t *testing.T) {
		t.Setenv("GRAIL_SQLITE_PATH", db)
		t.Setenv("GRAIL_TRUSTED_PROXIES", "broken-prefix")
		t.Setenv("GRAIL_ADDR", "invalid address")
		t.Setenv("RESET_KEY", "")
		if err := run(); err == nil || !strings.Contains(err.Error(), "invalid trusted proxy prefix") {
			t.Fatal(err)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := testcases.Reexec(ctx, "-test.run=^TestServerLifecycle$")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GRAIL_CAMPFIRE_SERVER_CHILD=1", "GRAIL_SQLITE_PATH="+db, "GRAIL_ADDR=127.0.0.1:0", "GRAIL_TRUSTED_PROXIES=", "GRAIL_RELOAD_VIEWS=1", "RESET_KEY=")
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if t.Failed() {
			cancel()
		}
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	}()
	logs := bufio.NewScanner(stderr)
	if !logs.Scan() {
		t.Fatal("server did not start", logs.Err())
	}
	_, addr, ok := strings.Cut(logs.Text(), "listening addr=")
	if !ok {
		t.Fatal(logs.Text())
	}
	get := func(path string) string {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, "GET", "http://"+addr+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if closeErr := res.Body.Close(); closeErr != nil {
				t.Error(closeErr)
			}
		}()
		body, err := io.ReadAll(res.Body)
		if res.StatusCode != 200 || err != nil {
			t.Fatal(res.Status, err)
		}
		return string(body)
	}
	get("/up")
	original := get("/first_run")
	if !strings.Contains(original, "Set up Campfire") {
		t.Fatal("missing signup")
	}
	edit := func(text string) {
		if err := os.WriteFile(filepath.Join(dir, "web/views/authentication/registration/show.html.grail"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	edit("broken {{ data.Missing }}")
	if !strings.Contains(get("/first_run"), "Add your avatar") || !logs.Scan() || !strings.Contains(logs.Text(), "view reload:") {
		t.Fatal("missing fallback or diagnostic", logs.Text())
	}
	edit("<p>recovered</p>")
	if !strings.Contains(get("/first_run"), "<p>recovered</p>") {
		t.Fatal("did not reload repaired template")
	}
	socket := subscribeForShutdown(t, ctx, db, "http://"+addr)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	disconnect := readFrame(t, ctx, socket)
	if disconnect.Type != "disconnect" || disconnect.Reason != "server_restart" || !disconnect.Reconnect {
		t.Fatal(disconnect)
	}
	if _, _, err := socket.Read(ctx); websocket.CloseStatus(err) != websocket.StatusNormalClosure {
		t.Fatalf("shutdown: %v", err)
	}
	reports := 0
	for logs.Scan() {
		if strings.Contains(logs.Text(), "private cleanup detail") {
			t.Fatal("logged raw database error")
		}
		if strings.Contains(logs.Text(), "source=campfire.presence") {
			reports++
		}
		t.Log(logs.Text())
	}
	if err := logs.Err(); err != nil {
		t.Fatal(err)
	}
	if reports != 1 {
		t.Fatalf("expected one presence cleanup report, got %d", reports)
	}
}

type frame struct {
	Type, Reason, Identifier string
	Message                  jsontext.Value
	Reconnect                bool
}

func readFrame(t *testing.T, ctx context.Context, socket *websocket.Conn) frame {
	t.Helper()
	for {
		var f frame
		if err := wsjson.Read(ctx, socket, &f); err != nil {
			t.Fatal(err)
		}
		if f.Type == "ping" {
			continue
		}
		return f
	}
}

func subscribeForShutdown(t *testing.T, ctx context.Context, path, origin string) *websocket.Conn {
	t.Helper()
	db, err := sqlite.OpenPool(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	token, err := accounts.SetUp(ctx, db, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	socket, _, err := websocket.Dial(ctx, origin+"/cable", &websocket.DialOptions{
		HTTPHeader:   http.Header{"Origin": {origin}, "Cookie": {"session_token=" + token}},
		Subprotocols: []string{actioncable.Protocol},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := socket.CloseNow(); err != nil && !errors.Is(err, net.ErrClosed) {
			t.Error(err)
		}
	})
	if f := readFrame(t, ctx, socket); f.Type != "welcome" {
		t.Fatal(f)
	}
	const sidebar = `{"channel":"SidebarChannel"}`
	const presence = `{"channel":"PresenceChannel","room_id":1}`
	subscribe := func(id string) {
		t.Helper()
		if err := wsjson.Write(ctx, socket, map[string]string{"command": "subscribe", "identifier": id}); err != nil {
			t.Fatal(err)
		}
	}
	subscribe(sidebar)
	if f := readFrame(t, ctx, socket); f.Type != "confirm_subscription" || f.Identifier != sidebar {
		t.Fatal(f)
	}
	subscribe(presence)
	// Enter publishes a read receipt to the existing sidebar. Its delivery
	// can race the new subscription confirmation. Check both before SIGTERM.
	ack, receipt := readFrame(t, ctx, socket), readFrame(t, ctx, socket)
	if ack.Identifier == sidebar {
		ack, receipt = receipt, ack
	}
	if ack.Type != "confirm_subscription" || ack.Identifier != presence {
		t.Fatal(ack)
	}
	var text string
	var read struct {
		Room int64 `json:"room_id"`
	}
	if receipt.Identifier != sidebar || receipt.Type != "" || json.Unmarshal(receipt.Message, &text) != nil || json.Unmarshal([]byte(text), &read) != nil || read.Room != 1 {
		t.Fatal(receipt)
	}
	// A failed Leave during shutdown must reach the default subscriber.
	if _, err := db.ExecContext(ctx, `CREATE TRIGGER reject_leave BEFORE DELETE ON visits
 BEGIN SELECT RAISE(ABORT, 'private cleanup detail'); END`); err != nil {
		t.Fatal(err)
	}
	return socket
}

func TestServerTimeouts(t *testing.T) {
	for _, key := range []string{"HTTP_READ_TIMEOUT", "HTTP_WRITE_TIMEOUT", "HTTP_IDLE_TIMEOUT"} {
		t.Setenv(key, "")
	}
	check := func(read, write, idle time.Duration) {
		t.Helper()
		s, err := serverConfig()
		if err != nil {
			t.Fatal(err)
		}
		if s.ReadHeaderTimeout != min(5*time.Second, read) || s.ReadTimeout != read || s.WriteTimeout != write || s.IdleTimeout != idle {
			t.Fatalf("header %v read %v write %v idle %v", s.ReadHeaderTimeout, s.ReadTimeout, s.WriteTimeout, s.IdleTimeout)
		}
	}
	check(5*time.Minute, 5*time.Minute, time.Minute)
	t.Setenv("HTTP_READ_TIMEOUT", "1")
	check(time.Second, 5*time.Minute, time.Minute)
	t.Setenv("HTTP_READ_TIMEOUT", "901")
	t.Setenv("HTTP_WRITE_TIMEOUT", "902")
	t.Setenv("HTTP_IDLE_TIMEOUT", "12")
	check(901*time.Second, 902*time.Second, 12*time.Second)
	for _, key := range []string{"HTTP_READ_TIMEOUT", "HTTP_WRITE_TIMEOUT", "HTTP_IDLE_TIMEOUT"} {
		for _, value := range []string{"0", "-1", "1.5", "2m", "9223372037"} {
			t.Setenv(key, value)
			if _, err := serverConfig(); err == nil || !strings.Contains(err.Error(), key) {
				t.Fatalf("%s=%q: %v", key, value, err)
			}
		}
		t.Setenv(key, "")
	}
}

func TestInvalidStartupTimeout(t *testing.T) {
	t.Setenv("HTTP_READ_TIMEOUT", "invalid")
	if err := run(); err == nil || !strings.Contains(err.Error(), "HTTP_READ_TIMEOUT") {
		t.Fatal(err)
	}
}
