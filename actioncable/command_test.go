package actioncable

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/coder/websocket"
)

func FuzzCommand(f *testing.F) {
	const id = `{"channel":"Chat"}`
	f.Add(`{"command":"message","identifier":"chat","data":"{}"}`)
	f.Add(`{"action":"send"}`)
	f.Add(`{}`)
	f.Add(`null`)
	f.Add("\xff")
	f.Fuzz(func(t *testing.T, raw string) {
		if len(raw) > 32<<10 {
			return
		}
		data := []byte(raw)
		if _, ok := decodeCommand(websocket.MessageBinary, data); ok {
			t.Fatal("binary command")
		}
		if cmd, ok := decodeCommand(websocket.MessageText, data); ok {
			if !utf8.ValidString(raw) || !json.Valid(data) || strings.TrimSpace(cmd.Identifier) == "" {
				t.Fatal("invalid frame accepted")
			}
		}
		// Put the mutated string inside a valid frame to reach action dispatch.
		frame, err := json.Marshal(map[string]string{"command": "message", "identifier": id, "data": raw})
		if err != nil {
			t.Fatal(err)
		}
		cmd, ok := decodeCommand(websocket.MessageText, frame)
		if !ok || cmd.Identifier != id || cmd.Command != "message" {
			t.Fatal("lost message")
		}
		calls := 0
		handle := func(_ context.Context, payload json.RawMessage) (any, error) {
			calls++
			if string(payload) != cmd.Data {
				t.Fatal("payload changed")
			}
			return nil, nil
		}
		sub := &subscription{ctx: t.Context(), id: id, channel: Channel{Actions: map[string]Action{"receive": handle, "send": handle}}}
		c := session{subs: map[string]*subscription{id: sub}}
		err = c.execute(Connection{}, cmd)
		if err != nil && calls != 0 {
			t.Fatal("rejected action ran")
		}
		if cmd.Data == "{}" || cmd.Data == `{"action":"send"}` {
			if err != nil || calls != 1 {
				t.Fatal(calls, err)
			}
		}
		if !json.Valid([]byte(cmd.Data)) || strings.TrimSpace(cmd.Data) == "null" {
			if err == nil {
				t.Fatal("accepted malformed message")
			}
		}
	})
}
