package actioncable_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os/exec"
	"reflect"
	"testing"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/internal/testcases"
)

func history(_ context.Context, raw json.RawMessage) (any, error) {
	var data struct{ Items actioncable.Replies }
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	return data.Items, nil
}

func replyServer(actions map[string]actioncable.Action) *actioncable.Server {
	return &actioncable.Server{Heartbeat: time.Minute, Connect: func(*http.Request) (actioncable.Connection, error) {
		return actioncable.Connection{Channels: map[string]actioncable.Subscribe{
			"History": func(context.Context, json.RawMessage) (actioncable.Channel, error) {
				return actioncable.Channel{Actions: actions}, nil
			},
		}}, nil
	}}
}

const roomA = `{"channel":"History","room":1}`
const roomB = `{"channel":"History","room":2}`

func TestActionReplies(t *testing.T) {
	c := open(t, replyServer(map[string]actioncable.Action{
		"history": history,
		"reject": func(context.Context, json.RawMessage) (any, error) {
			return actioncable.Replies{"private"}, actioncable.ErrReject
		},
		"receive": func(context.Context, json.RawMessage) (any, error) { return []int{1, 2}, nil },
	}))
	c.expect("welcome", "")
	for _, id := range []string{roomA, roomB} {
		c.send("subscribe", id, "")
		c.expect("confirm_subscription", id)
	}
	c.send("message", roomA, `{"action":"history","items":[]}`)
	c.send("message", roomB, `{"action":"history","items":["first",null,"last"]}`)
	c.send("message", roomA, `{"action":"reject"}`)
	c.send("message", roomA, `{}`)
	c.send("message", roomB, `{}`)
	for _, want := range []any{"first", nil, "last"} {
		if got := c.expect("", roomB).Message; got != want {
			t.Fatalf("got %v want %v", got, want)
		}
	}
	c.expect("reject_subscription", roomA)
	if got := c.expect("", roomB).Message; !reflect.DeepEqual(got, []any{float64(1), float64(2)}) {
		t.Fatal(got)
	}
}

func TestRailsActionReplies(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	cmd := exec.CommandContext(t.Context(), "ruby", "-I"+root+"/actioncable/lib", "-I"+root+"/activesupport/lib", "testdata/replies.rb")
	var input bytes.Buffer
	c := open(t, replyServer(map[string]actioncable.Action{"history": history}))
	c.expect("welcome", "")
	for _, id := range []string{roomA, roomB} {
		c.send("subscribe", id, "")
		c.expect("confirm_subscription", id)
	}
	for i, raw := range []string{
		`{"action":"history","items":[]}`,
		`{"action":"history","items":[["x","y"],null,false,{"text":"café"}]}`,
		`{"action":"history","items":["done"]}`,
	} {
		id := []string{roomA, roomB}[i%2]
		if err := json.NewEncoder(&input).Encode([]any{id, json.RawMessage(raw)}); err != nil {
			t.Fatal(err)
		}
		c.send("message", id, raw)
	}
	cmd.Stdin = &input
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var frames int
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		var want frame
		if err := dec.Decode(&want); err != nil {
			t.Fatal(err)
		}
		if got := c.expect("", want.Identifier); !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v want %+v", got, want)
		}
		frames++
	}
	if frames != 5 {
		t.Fatalf("Rails produced %d replies", frames)
	}
	c.send("unsubscribe", roomA, "")
	c.send("subscribe", roomA, "")
	c.expect("confirm_subscription", roomA)
}

func TestReplyEncodingFailure(t *testing.T) {
	c := open(t, replyServer(map[string]actioncable.Action{
		"receive": func(context.Context, json.RawMessage) (any, error) {
			return actioncable.Replies{"sent", make(chan int), "unreachable"}, nil
		},
	}))
	c.expect("welcome", "")
	c.send("subscribe", roomA, "")
	c.expect("confirm_subscription", roomA)
	c.send("message", roomA, `{}`)
	if got := c.expect("", roomA).Message; got != "sent" {
		t.Fatal(got)
	}
	if f := c.expect("disconnect", ""); f.Reconnect == nil || !*f.Reconnect {
		t.Fatal(f)
	}
}
