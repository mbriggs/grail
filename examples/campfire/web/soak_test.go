//go:build soak

package web_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/internal/testcases"
	queues "github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web/webtest"
)

func TestSoak(t *testing.T) {
	const jobs queues.Queue[int] = "soak"
	if path := os.Getenv("GRAIL_KILL_CHAT_WORKER"); path != "" {
		pool, openErr := sqlite.Open(t.Context(), path)
		if openErr != nil {
			t.Fatal(openErr)
		}
		defer func() {
			if err := pool.Close(); err != nil {
				t.Error(err)
			}
		}()
		poll, registerErr := jobs.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, _ int) error {
			if _, err := (cable.Log{DB: tx}).Broadcast(ctx, "soak", []byte("uncommitted")); err != nil {
				return err
			}
			return testcases.AwaitKill(ctx)
		}).Poll(pool)
		if registerErr != nil {
			t.Fatal(registerErr)
		}
		ran, err := poll(t.Context())
		t.Fatalf("worker exited before crash: ran=%t err=%v", ran, err)
	}
	db, token, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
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
	cookie := requestCookie("session_token", token)
	connections := 0
	reconnect := func(ctx context.Context, base string) error {
		ws, _, err := websocket.Dial(ctx, base+"/cable", &websocket.DialOptions{
			HTTPHeader:   http.Header{"Origin": {base}, "Cookie": {cookie.String()}},
			Subprotocols: []string{actioncable.Protocol},
		})
		if err != nil {
			return err
		}
		defer func() { _ = ws.CloseNow() }()
		connections++
		if err := readCable(ctx, ws, "welcome", ""); err != nil {
			return err
		}
		if connections%5 != 1 {
			return nil // Simulate a tab disappearing immediately after connection.
		}
		const id = `{"channel":"TypingNotificationsChannel","room_id":1}`
		if err := wsjson.Write(ctx, ws, map[string]string{"command": "subscribe", "identifier": id}); err != nil {
			return err
		}
		if err := readCable(ctx, ws, "confirm_subscription", id); err != nil {
			return err
		}
		if err := wsjson.Write(ctx, ws, map[string]string{"command": "message", "identifier": id, "data": `{"action":"start"}`}); err != nil {
			return err
		}
		return readCable(ctx, ws, "", id)
	}
	log := cable.Log{DB: records}
	path := testdb.SQLitePath(t, db)
	var sequence, crashes int
	poll, registerErr := jobs.Handle(func(ctx context.Context, _ int64, value int) error {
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
	}).Poll(records)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	var initial int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM grail_cable_topics").Scan(&initial); err != nil {
		t.Fatal(err)
	}
	work := func(ctx context.Context, _ string) error {
		sequence++
		if err := jobs.Submit(ctx, records, sequence); err != nil {
			return err
		}
		if sequence%3000 == 1 {
			if err := testcases.KillChild(ctx, "TestSoak", "GRAIL_KILL_CHAT_WORKER="+path); err != nil {
				return err
			}
			// A dead process cannot renew this lease. Advance its expiry
			// without pausing the traffic generator for a real lease period.
			res, err := db.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=0 WHERE queue='soak' AND token IS NOT NULL")
			if err != nil {
				return err
			}
			rows, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if rows != 1 {
				return fmt.Errorf("abandoned leases: %d, want 1", rows)
			}
			crashes++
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
	testcases.Soak(t, app, []string{"/rooms/1", "/rooms/1"}, cookie,
		testcases.SoakTask{Name: "typing socket", Run: reconnect},
		testcases.SoakTask{Name: "broadcast worker", Run: work},
		testcases.SoakTask{Name: "avatar upload", Run: avatarUpdates(t, app, cookie)})
	t.Logf("%d jobs, %d connections, %d worker kills", sequence, connections, crashes)
	var heads, messages int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*),(SELECT count(*) FROM grail_cable_messages) FROM grail_cable_topics").Scan(&heads, &messages); err != nil {
		t.Fatal(err)
	}
	if heads > initial+4 || messages > 30 {
		t.Fatal("unbounded retention", initial, heads, messages)
	}
}

func readCable(ctx context.Context, ws *websocket.Conn, kind, id string) error {
	var event struct {
		Type, Identifier string
		Message          struct {
			Action string
			User   struct{ ID int }
		}
	}
	if err := wsjson.Read(ctx, ws, &event); err != nil {
		return err
	}
	if event.Type != kind || event.Identifier != id || (kind == "" && (event.Message.Action != "start" || event.Message.User.ID != 1)) {
		return fmt.Errorf("unexpected cable frame: %+v", event)
	}
	return nil
}

// Replace one profile image regularly so uploads exercise real multipart
// handling and SQLite writes without accumulating fixtures over a long run.
func avatarUpdates(t *testing.T, app *web.Application, session *http.Cookie) func(context.Context, string) error {
	t.Helper()
	const path = "/users/me/profile"
	page := signedIn(t, app, session.Value).Get(path, http.StatusOK)
	cookies := page.Result().Cookies()
	var avatar bytes.Buffer
	if err := png.Encode(&avatar, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	form := webtest.Multipart(t, path, url.Values{
		"authenticity_token": {webtest.Token(t, page)},
		"_method":            {"PATCH"},
	}, webtest.File{Field: "user[avatar]", Name: "soak.png", Data: avatar.Bytes()})
	body, err := io.ReadAll(form.Body)
	if err != nil {
		t.Fatal(err)
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	t.Cleanup(client.CloseIdleConnections)
	round := 0
	return func(ctx context.Context, base string) error {
		round++
		if round%50 != 1 {
			return nil
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", form.Header.Get("Content-Type"))
		req.Header.Set("Origin", base)
		req.AddCookie(session)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		_, readErr := io.Copy(io.Discard, resp.Body)
		closeErr := resp.Body.Close()
		if resp.StatusCode != http.StatusFound {
			return fmt.Errorf("avatar update: %s", resp.Status)
		}
		return errors.Join(readErr, closeErr)
	}
}
