package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/internal/testcases"
)

func twoRooms(t *testing.T, db *pgxpool.Pool) (*browser, []string) {
	t.Helper()
	ada, _ := installed(t, db)
	expect(t, ada.request("/rooms/closeds", url.Values{"room[name]": {"Private"}, "user_ids[]": {"1"}}, nil), 302, "/rooms/2")
	verifier, err := streamVerifier(testStreamKey, "")
	check(t, err)
	var tokens []string
	for _, room := range []string{"1", "2"} {
		name := base64.RawURLEncoding.EncodeToString([]byte("gid://campfire/Room/"+room)) + ":messages"
		token, err := verifier.Sign(name, time.Time{})
		check(t, err)
		tokens = append(tokens, token)
	}
	return ada, tokens
}

func TestTwoRoomSubscriptions(t *testing.T) {
	t.Parallel()
	db := database(t)
	ada, tokens := twoRooms(t, db)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	dial := socketServer(t, db)
	id := func(token string) string {
		return fmt.Sprintf(`{"channel":"RoomMessagesChannel","signed_stream_name":%q}`, token)
	}
	first, second := id(tokens[0]), id(tokens[1])
	connect := func() roomSocket {
		s := roomSocket{t, ctx, dial(ada)}
		s.expect("welcome", "")
		return s
	}
	s := connect()
	for _, room := range []string{first, second} {
		s.subscribe(room, "confirm_subscription")
		s.expect("", room)
	}
	_, err := db.Exec(ctx, "DELETE FROM memberships WHERE room_id=1 AND user_id=1")
	check(t, err)
	// Both channels wake. Their producers have no cross-channel ordering.
	rejected, refreshed := false, false
	for !rejected || !refreshed {
		frame := s.next()
		switch {
		case frame.Type == "reject_subscription" && frame.Identifier == first && !rejected:
			rejected = true
		case frame.Type == "" && frame.Identifier == second && !refreshed:
			var html string
			check(t, json.Unmarshal(frame.Message, &html))
			if html != `<turbo-stream action="refresh"></turbo-stream>` {
				t.Fatal(html)
			}
			refreshed = true
		default:
			t.Fatalf("unexpected membership response: %+v", frame)
		}
	}
	post := func(s roomSocket) {
		_, err := (chat.User{ID: 1}).Post(ctx, db, 2, chat.Post{Body: "still visible"})
		check(t, err)
		if !strings.Contains(string(s.expect("", second)), "still visible") {
			t.Fatal("missing second room message")
		}
	}
	post(s)
	check(t, s.ws.CloseNow())
	again := connect()
	again.subscribe(first, "reject_subscription")
	again.subscribe(second, "confirm_subscription")
	again.expect("", second)
	post(again)
	saved := ada.cookies["session_token"]
	expect(t, ada.request("/session", url.Values{"_method": {"DELETE"}}, nil), 302, "/")
	again.expect("disconnect", "")
	ada.cookies["session_token"] = saved
	connectAfterLogout := roomSocket{t, ctx, dial(ada)}
	connectAfterLogout.expect("disconnect", "")
}

func TestRailsRoomSubscriptions(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	db := database(t)
	ada, tokens := twoRooms(t, db)
	endpoint := "ws" + strings.TrimPrefix(liveServer(t, db, web.Origin), "http") + "/cable"
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	bundle := filepath.Join(root, "actioncable/app/assets/javascripts/actioncable.esm.js")
	cmd := exec.CommandContext(ctx, "node", "testdata/rooms_client.mjs", bundle, endpoint, web.Origin, tokens[0], tokens[1])
	cmd.Env = append(os.Environ(), "SESSION_COOKIE="+ada.cookies["session_token"].String())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	check(t, err)
	check(t, cmd.Start())
	defer func() {
		if t.Failed() {
			cancel()
		}
		if err := cmd.Wait(); err != nil {
			t.Errorf("Rails client: %v: %.1000s", err, stderr.String())
		}
	}()
	steps := bufio.NewScanner(out)
	for _, want := range []string{"revoke", "publish", "logout", "disconnected"} {
		if !steps.Scan() || steps.Text() != want {
			t.Fatalf("expected %s, got %q (%v)", want, steps.Text(), steps.Err())
		}
		switch want {
		case "revoke":
			_, err = db.Exec(ctx, "DELETE FROM memberships WHERE room_id=1 AND user_id=1")
			check(t, err)
		case "publish":
			_, err = (chat.User{ID: 1}).Post(ctx, db, 2, chat.Post{Body: "still visible"})
			check(t, err)
		case "logout":
			expect(t, ada.request("/session", url.Values{"_method": {"DELETE"}}, nil), 302, "/")
		}
	}
	if steps.Scan() || steps.Err() != nil {
		t.Fatal(steps.Text(), steps.Err())
	}
}
