package actioncable_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/internal/testcases"
)

func railsBundle(t *testing.T) string {
	t.Helper()
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	bundle := filepath.Join(root, "actioncable", "app", "assets", "javascripts", "actioncable.esm.js")
	if _, err := os.Stat(bundle); err != nil {
		t.Fatalf("Rails client bundle missing at %s: %v", bundle, err)
	}
	if err := exec.CommandContext(t.Context(), "node", "-e", "process.exit(typeof WebSocket === 'function' ? 0 : 1)").Run(); err != nil {
		t.Fatalf("Rails client requires Node with WebSocket: %v", err)
	}
	return bundle
}

func TestRailsClient(t *testing.T) {
	bundle := railsBundle(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	closed := make(chan struct{})
	server := httptest.NewServer(&actioncable.Server{Connect: func(*http.Request) (actioncable.Connection, error) {
		return actioncable.Connection{Channels: map[string]actioncable.Subscribe{
			"Crash": func(context.Context, json.RawMessage) (actioncable.Channel, error) {
				return actioncable.Channel{Actions: map[string]actioncable.Action{
					"fail": func(context.Context, json.RawMessage) (any, error) { panic("private") },
				}}, nil
			},
			"Echo": func(_ context.Context, raw json.RawMessage) (actioncable.Channel, error) {
				var id struct {
					Room int `json:"room_id"`
				}
				if err := json.Unmarshal(raw, &id); err != nil || id.Room != 7 {
					return actioncable.Channel{}, actioncable.ErrReject
				}
				return actioncable.Channel{Actions: map[string]actioncable.Action{
					"say":     func(_ context.Context, data json.RawMessage) (any, error) { return data, nil },
					"history": history,
				}, Close: func() { close(closed) }}, nil
			},
		}}, nil
	}})
	defer server.Close()
	cmd := exec.CommandContext(ctx, "node", "testdata/client.mjs", bundle, "ws"+strings.TrimPrefix(server.URL, "http"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	select {
	case <-closed:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
