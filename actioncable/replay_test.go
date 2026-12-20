package actioncable_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
)

func TestRailsReplay(t *testing.T) {
	bundle := railsBundle(t)
	t.Run("PostgreSQL", func(t *testing.T) { replay(t, bundle, cable.Postgres{DB: testdb.Postgres(t, cable.Migrations())}) })
	t.Run("SQLite", func(t *testing.T) { replay(t, bundle, sqliteLog(t)) })
}

type retainedLog interface {
	cable.Reader
	actioncable.Broadcaster
	Trim(context.Context, time.Time, int) (int64, error)
}

// The client requests one position at a time. Force retention past the
// first page before the client can ask for the second. Never skip a gap.
func replay(t *testing.T, bundle string, log retainedLog) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for _, value := range []string{"first", "missed"} {
		if _, err := log.Broadcast(ctx, "slow", []byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	listener := cable.Stream{Source: log, BatchSize: 1}.Shared()
	subscribe := func(_ context.Context, params json.RawMessage) (actioncable.Channel, error) {
		var id struct {
			Topic string
			After int64
		}
		if json.Unmarshal(params, &id) != nil || id.Topic != "slow" && id.Topic != "live" {
			return actioncable.Channel{}, actioncable.ErrReject
		}
		sub, err := listener.Resume(id.Topic, id.After)
		if err != nil {
			return actioncable.Channel{}, err
		}
		next := func(ctx context.Context, _ json.RawMessage) (any, error) {
			ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			msg, err := sub.Next(ctx)
			if errors.Is(err, cable.ErrGap) {
				return nil, actioncable.ErrReject
			}
			if err != nil {
				return nil, err
			}
			if id.Topic == "slow" && msg.Position == 1 {
				n, err := log.Trim(ctx, time.Now().Add(time.Hour), 10)
				if err != nil || n != 2 {
					return nil, errors.Join(fmt.Errorf("trimmed %d of 2 messages", n), err)
				}
				for _, topic := range []string{"slow", "live"} {
					if _, err := log.Broadcast(ctx, topic, []byte("after trim")); err != nil {
						return nil, err
					}
				}
			}
			return []any{id.Topic, msg.Position, string(msg.Payload)}, nil
		}
		return actioncable.Channel{Close: sub.Close, Actions: map[string]actioncable.Action{"next": next}}, nil
	}
	server := httptest.NewServer(&actioncable.Server{Connect: func(*http.Request) (actioncable.Connection, error) {
		return actioncable.Connection{Channels: map[string]actioncable.Subscribe{"Replay": subscribe}}, nil
	}})
	defer server.Close()
	cmd := testcases.Node(ctx, "testdata/replay.mjs", bundle, "ws"+strings.TrimPrefix(server.URL, "http"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
