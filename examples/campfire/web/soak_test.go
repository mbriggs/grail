//go:build soak

package web_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/internal/testcases"
	queues "github.com/mbriggs/grail/job/sqlite"
)

func TestSoak(t *testing.T) {
	db, token, _ := twoReaders(t)
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if err := app.Sockets.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	}()
	cookie := &http.Cookie{Name: "session_token", Value: token}
	reconnect := func(ctx context.Context, base string) error {
		ws, _, err := websocket.Dial(ctx, base+"/cable", &websocket.DialOptions{
			HTTPHeader:   http.Header{"Origin": {base}, "Cookie": {cookie.String()}},
			Subprotocols: []string{actioncable.Protocol},
		})
		if err != nil {
			return err
		}
		defer ws.CloseNow()
		_, msg, err := ws.Read(ctx)
		if err != nil {
			return err
		}
		var event struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(msg, &event); err != nil {
			return err
		}
		if event.Type != "welcome" {
			return fmt.Errorf("socket response %q", event.Type)
		}
		return nil
	}
	const jobs queues.Queue[int] = "soak"
	log := cable.SQLite{DB: db}
	var sequence int
	poll := jobs.Poll(db, func(ctx context.Context, _ int64, value int) error {
		if value != sequence {
			return errors.New("job sequence changed")
		}
		position, err := log.Broadcast(ctx, "soak", []byte("message"))
		if err != nil {
			return err
		}
		if position != int64(value) {
			return fmt.Errorf("topic position %d, want %d", position, value)
		}
		return nil
	})
	var initial int
	if err := db.QueryRow("SELECT count(*) FROM grail_cable_topics").Scan(&initial); err != nil {
		t.Fatal(err)
	}
	work := func(ctx context.Context, _ string) error {
		sequence++
		if err := jobs.Enqueue(ctx, db, sequence); err != nil {
			return err
		}
		ran, err := poll(ctx)
		if err != nil {
			return err
		}
		if !ran {
			return errors.New("queued job not claimed")
		}
		_, err = log.TrimOlderThan(ctx, time.Second, 50)
		return err
	}
	testcases.Soak(t, app, []string{"/rooms/1", "/rooms/1"}, cookie, reconnect, work)
	var heads, messages int
	if err := db.QueryRow("SELECT count(*),(SELECT count(*) FROM grail_cable_messages WHERE topic='soak') FROM grail_cable_topics").Scan(&heads, &messages); err != nil {
		t.Fatal(err)
	}
	if heads > initial+4 || messages > 30 {
		t.Fatal("unbounded retention", initial, heads, messages)
	}
}
