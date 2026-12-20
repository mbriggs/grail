package imports

import (
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testcases"
)

func collect(t *testing.T, p Plan, index int) []Message {
	t.Helper()
	var ms []Message
	if err := p.Messages(p.Rooms[index], func(m Message) error { ms = append(ms, m); return nil }); err != nil {
		t.Fatal(err)
	}
	return ms
}

func TestSlackMessages(t *testing.T) {
	p := fixture(t, "slack")
	ms := collect(t, p, 0)
	if len(ms) != 6 {
		t.Fatal(len(ms))
	}
	morning, reply, deploy, notes, guest, build := ms[0], ms[1], ms[2], ms[3], ms[4], ms[5]
	if morning.Key != "slack/message/C01/1709280000.000100" || reply.ReplyTo != morning.Key || !morning.CreatedAt.Equal(time.Unix(1709280000, 100000)) {
		t.Fatal(morning.Key, reply.ReplyTo, morning.CreatedAt)
	}
	if morning.Author.Email != "jason@37signals.com" || reply.Author.Name != "Mira Lund" || !p.Members["U03"].Deactivated || guest.Author.Name != "Pia Guest" || !guest.Author.Deactivated || deploy.Author.Name != "Deploybot" || !deploy.Author.Bot {
		t.Fatal("author mapping")
	}
	if len(morning.Reactions) != 2 || morning.Reactions[0].Content != "👍🏼" || morning.Reactions[0].People[0] != reply.Author || morning.Reactions[1].Content != ":partyparrot:" || len(morning.Reactions[1].People) != 2 {
		t.Fatal(morning.Reactions)
	}
	if notes.Files[0].Name != "notes.txt" || !strings.HasPrefix(notes.Files[0].URL, "https://files.slack.com/") || !slices.Equal(build.Parts, []string{"Build finished\nBuild 42\nAll *green*"}) {
		t.Fatal("file or attachment")
	}
	for i := range p.Rooms {
		collect(t, p, i)
	}
}

func TestDiscordMessages(t *testing.T) {
	p := fixture(t, "discord")
	ms := collect(t, p, 0)
	thread := collect(t, p, 1)
	if len(ms) != 3 || len(thread) != 1 || ms[0].Key != "discord/message/301" || ms[1].ReplyTo != ms[0].Key || thread[0].ReplyTo != ms[0].Key {
		t.Fatal("system event or incorrect thread")
	}
	if ms[0].Author.Name != "Mira Lund" || ms[0].Mentions[0].Name != "Otto" || ms[0].Reactions[0].Content != "👍" || ms[0].Reactions[1].Content != ":partyparrot:" || !ms[2].Author.Bot {
		t.Fatal("author, mention or reaction")
	}
	file := ms[1].Files[0]
	upload, err := p.Download(t.Context(), ms[1].Path, file, 7)
	if err != nil || upload == nil || upload.Filename != file.Name {
		t.Fatal("missing attachment", err)
	}
	defer testcases.Close(t, upload)
	b, err := io.ReadAll(upload)
	if err != nil || file.Name != "notes.txt" || string(b) != "Ship it" {
		t.Fatal(err)
	}
}

func TestMessageOrder(t *testing.T) {
	raw := `{"channel":{"id":"2","type":"GuildPrivateThread"},"messages":[
 {"id":"3","timestamp":"2024-01-01T00:00:01Z","type":20,"author":{"id":"4"},"embeds":[{"title":"Build","fields":[{"name":"Branch","value":"main"}]}]},
 {"id":"1","timestamp":"2024-01-01T01:00:00+01:00","author":{"id":"4"},"reference":{"messageId":"9"},"content":"link","embeds":[{"title":"preview"}]}]}`
	p, err := inspect([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	ms := collect(t, p, 0)
	if len(ms) != 2 || ms[0].ReplyTo != "discord/message/9" || ms[1].ReplyTo != "discord/message/2" || !slices.Equal(ms[0].Parts, []string{"link"}) || ms[1].Parts[0] != "Build\n**Branch**\nmain" {
		t.Fatal(ms)
	}
}

func TestSlackResume(t *testing.T) {
	p, err := inspect(bundle(t, "users.json", "[]", "channels.json", `[{"id":"C"}]`, "C/2024-01-01.json", `[
 {"type":"message","ts":"10.000001"},
 {"type":"message","ts":"9.999999","thread_ts":"9.999999","files":[{"mode":"external"},{"mode":"hidden_by_limit"},{"mode":"tombstone"}],"attachments":[{"from_url":"url","text":"preview"}]}]`, "C/2024-01-02.json", "["))
	if err != nil {
		t.Fatal(err)
	}
	stop := errors.New("interrupted")
	n := 0
	err = p.Messages(p.Rooms[0], func(m Message) error {
		n++
		if m.Key != "slack/message/C/9.999999" || m.ReplyTo != "" || len(m.Files)+len(m.Parts) != 0 {
			t.Fatal(m)
		}
		return stop
	})
	if !errtree.Exact(err, stop) || n != 1 {
		t.Fatal(n, err)
	}
	err = p.Messages(p.Rooms[0], func(m Message) error { n++; return nil })
	if n != 3 || !errors.Is(err, ErrUnreadable) {
		t.Fatal(n, err)
	}
	for _, bad := range []string{"", "1.", "123.-1", "1.0000000001", "253402300800"} {
		if _, err := slackTime(bad); !errors.Is(err, ErrUnreadable) {
			t.Fatal(bad, err)
		}
	}
}

func TestEmptyReactionIgnored(t *testing.T) {
	var m Message
	m.react("", []Person{{ID: "1"}})
	m.react("👍", []Person{{ID: "1"}})
	if len(m.Reactions) != 1 || m.Reactions[0].Content != "👍" {
		t.Fatalf("reactions: %#v", m.Reactions)
	}
}
