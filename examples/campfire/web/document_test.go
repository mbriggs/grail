package web

import (
	"fmt"
	"html/template"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/web"
)

// The old room and editor share the same timeline and head as the new
// documents. Allow the moved scripts and the leading newline consumed by textarea.
var oldDocuments = template.Must(template.Must(web.Templates().Funcs(template.FuncMap{
	"file": func(m chat.Message) (template.HTML, error) {
		var out strings.Builder
		err := oldMessages.ExecuteTemplate(&out, "file", m)
		return template.HTML(out.String()), err
	},
	"pageSize":  func() int { return chat.PageSize },
	"formatted": formatted,
}).ParseFS(files, "templates/session.html", "templates/messages.html")).ParseFiles("testdata/room_editor.html"))

func priorDocument(t testing.TB, name string, p *page) string {
	t.Helper()
	var b strings.Builder
	if err := oldDocuments.ExecuteTemplate(&b, name, p); err != nil {
		t.Fatal(err)
	}
	// The picker must scope both new and edited mentions to the form's room.
	room := p.Room.ID
	if name == "editMessage" || name == "editFrame" {
		room = p.Messages[0].RoomID
	}
	return strings.Replace(b.String(), `<div class="editor">`, fmt.Sprintf(`<div class="editor" data-room="%d">`, room), 1)
}

func checkDocument(t *testing.T, got template.HTML, want string, assets string) {
	t.Helper()
	// Only full documents receive the masked token in their head.
	const meta = `<meta name="csrf-param" content="authenticity_token">
<meta name="csrf-token" content="token&lt;&amp;&#34;">`
	want = strings.Replace(want, "</head>", meta+"</head>", 1)
	const start = `<textarea name="message[body]" rows="3" aria-label="Message" placeholder="Write a message…">`
	want = strings.Replace(want, start, start+"\n", 1)
	for _, asset := range strings.Fields(assets) {
		script := `<script defer src="/assets/` + asset + `.js"></script>` + "\n"
		if strings.Count(want, script) != 1 {
			t.Fatalf("missing or repeated %q", asset)
		}
		want = strings.Replace(want, script, "", 1)
		want = strings.Replace(want, "</body>", script+"</body>", 1)
	}
	if want != string(got) {
		i := 0
		for i < len(got) && i < len(want) && got[i] == want[i] {
			i++
		}
		t.Fatalf("byte %d: want %q, got %q", i, want[i:min(len(want), i+160)], got[i:min(len(got), i+160)])
	}
}

func roomFixture(n int) *page {
	p := timelineFixture(n)
	p.Token = `token<&"`
	p.Rooms = []chat.Room{{ID: 1, Name: "Staff & <friends>", Kind: "closed"}, {ID: 2, Name: "Bob", Kind: "direct"}, p.Room}
	p.Rooms[2].Kind = "open"
	p.Rooms[2].Name = "All"
	p.Room = p.Rooms[2]
	p.Name = p.Viewer.Name
	p.DraftScope = `draft" q`
	p.Cursor.Search = "a <b>"
	p.Stream = "stream&"
	return p
}

func TestRoomDocument(t *testing.T) {
	run := testcases.Expect(t, 4*16)
	for room := range 4 {
		for mask := range 16 {
			run(fmt.Sprintf("%d/%04b", room, mask), func(t *testing.T) {
				p := roomFixture(2)
				assets := "messages picture audio emoji-prompt editor boosts composer"
				if room == 0 {
					p.Room = chat.Room{}
					p.Messages = nil
					assets = ""
				} else {
					p.Room = p.Rooms[room-1]
					for i := range p.Messages {
						p.Messages[i].RoomID = p.Room.ID
					}
				}
				p.Manage = mask&1 != 0
				p.Live = mask&2 != 0
				p.CanCreate = mask&4 != 0
				p.Unread = map[int64]bool{1: mask&8 != 0, 2: mask&8 == 0}
				got, err := p.roomHTML(p.Token)
				if err != nil {
					t.Fatal(err)
				}
				checkDocument(t, got, priorDocument(t, "room", p), assets)
			})
		}
	}
}

func TestEditDocument(t *testing.T) {
	run := testcases.Expect(t, 16)
	for mask := range 16 {
		run(fmt.Sprintf("%04b", mask), func(t *testing.T) {
			p := roomFixture(1)
			m := &p.Messages[0]
			m.Body = "\n</textarea><script>x</script>"
			if mask&1 != 0 {
				m.Filename = "A<&.mp3"
				m.HasPreview = true
			}
			if mask&2 != 0 {
				m.BodyHtml = "<p><b>hi</b><script>x</script></p>"
			}
			if mask&4 != 0 {
				p.Alert = "<wrong>"
			}
			frame := mask&8 != 0
			name, assets := "editMessage", "emoji-prompt editor"
			if frame {
				name, assets = "editFrame", ""
			}
			got, err := editHTML(messageViews.Snapshot(), *m, formatted(*m), p.Token, p.Alert, frame)
			if err != nil {
				t.Fatal(err)
			}
			want := priorDocument(t, name, p)
			if !frame {
				want = strings.Replace(want, "<body class=\"settings\"><main>", "\n<body class=\"settings\">\n<main>", 1)
				want = strings.Replace(want, "</main></body>", "</main>\n</body>", 1)
			}
			checkDocument(t, got, want, assets)
		})
	}
}

func BenchmarkRoomDocument(b *testing.B) {
	for _, n := range []int{0, 40} {
		p := roomFixture(n)
		if n == 0 {
			p.Room = chat.Room{}
		}
		b.Run(fmt.Sprintf("%d/previous", n), func(b *testing.B) {
			for b.Loop() {
				priorDocument(b, "room", p)
			}
		})
		b.Run(fmt.Sprintf("%d/typed", n), func(b *testing.B) {
			for b.Loop() {
				if _, err := p.roomHTML(p.Token); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
