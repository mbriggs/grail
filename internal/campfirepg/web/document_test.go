package web

import (
	"bytes"
	"fmt"
	"html/template"
	"io"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/web"
)

// The old room and editor share the same timeline and static assets as the new
// documents. Allow the moved scripts and the leading newline consumed by textarea.
var oldDocuments = template.Must(template.Must(template.New("reference").Funcs(template.FuncMap{
	"asset": publicAssets.Path,
	"file": func(m chat.Message) (template.HTML, error) {
		var out strings.Builder
		err := oldMessages.ExecuteTemplate(&out, "file", m)
		return template.HTML(out.String()), err
	},
	"pageSize":  func() int { return chat.PageSize },
	"formatted": formatted,
}).ParseFS(files, "templates/layouts/_assets.html.grail")).ParseFiles("testdata/room_editor.html", "testdata/messages.html", "testdata/searches.html"))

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
	// Script sections retain the indentation from their declaring partial.
	prefixes := map[string]string{"picture": "\t\t\t\t", "audio": "\t\t\t\t", "emoji-prompt": "\t\t\t", "editor": "\t\t", "boosts": "\t", "composer": "\t\t\t\t"}
	if assets == "emoji-prompt editor" {
		prefixes["emoji-prompt"] = ""
	}
	for _, asset := range strings.Fields(assets) {
		script := `<script defer src="/assets/` + asset + `.js"></script>` + "\n"
		if strings.Count(want, script) != 1 {
			t.Fatalf("missing or repeated %q", asset)
		}
		want = strings.Replace(want, script, "", 1)
		want = strings.Replace(want, "</body>", prefixes[asset]+script+"</body>", 1)
	}
	if assets != "" {
		tail := "\t\t\t"
		if assets == "emoji-prompt editor" {
			tail = "\t"
		}
		want = strings.Replace(want, "</body>", tail+"</body>", 1)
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

// The legacy templates and typed layouts read the same static asset tags.
// A change to the typed set must never pick up a different revision from the reference documents.
func TestDocumentHead(t *testing.T) {
	const head web.View[*messageDocument, string] = "templates/layouts/_head.html.grail"
	const assets = "templates/layouts/_assets.html.grail"
	source := fstest.MapFS{}
	for _, path := range []string{string(head), assets} {
		data, err := files.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		source[path] = &fstest.MapFile{Data: data}
	}
	tags := string(source[assets].Data)
	if strings.Contains(tags, "{{") || strings.Contains(tags, "{%") {
		t.Fatal("shared asset tags must remain static")
	}
	views, err := web.LoadViews(source, head)
	if err != nil {
		t.Fatal(err)
	}
	const title = `</title><script>alert("x")</script>&`
	var legacy strings.Builder
	if err := oldDocuments.ExecuteTemplate(&legacy, "head", title); err != nil {
		t.Fatal(err)
	}
	first := views.Snapshot()
	source[assets].Data = []byte(strings.Replace(tags, "/assets/campfire.css", "/assets/next.css", 1))
	if err := views.Reload(source); err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{"", `"><script>bad()</script>&`} {
		var meta strings.Builder
		if err := oldDocuments.ExecuteTemplate(&meta, "csrf_meta", token); err != nil {
			t.Fatal(err)
		}
		want := strings.Replace(legacy.String(), "</head>", meta.String()+"</head>", 1)
		for _, snapshot := range []*web.ViewSnapshot{first, views.Snapshot()} {
			d := new(messageDocument)
			d.Title(title)
			if snapshot != first {
				want = strings.Replace(want, "/assets/campfire.css", "/assets/next.css", 1)
			}
			got, err := head.Render(snapshot, d, token)
			if err != nil || string(got) != want {
				t.Fatalf("head %q, want %q: %v", got, want, err)
			}
		}
	}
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
				want = strings.Replace(want, "<body class=\"settings\"><main>", "\n<body class=\"settings\">\n\t<main>", 1)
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

func (p *page) Timeline() (template.HTML, error) {
	return p.timelineHTML(messageViews.Snapshot())
}

func (p *page) searchDocument() (template.HTML, error) {
	var out strings.Builder
	err := p.search(&out, p.Token, nil)
	return template.HTML(out.String()), err
}

const oldResults web.View[ApplicationHelper, messageList] = "testdata/results.html.grail"

var oldListViews = mustViews(web.LoadViews(os.DirFS("."), oldResults))

type priorSearch struct {
	*page
	Recent []chat.Search
}

func (p priorSearch) SearchResults() (template.HTML, error) {
	list, err := p.messageList(messageViews.Snapshot())
	if err != nil {
		return "", err
	}
	return oldResults.Render(oldListViews.Snapshot(), ApplicationHelper{}, list)
}

func (p *page) priorSingle(out io.Writer) error {
	body, err := p.Timeline()
	if err != nil {
		return err
	}
	return oldDocuments.ExecuteTemplate(out, "single", struct {
		Room     chat.Room
		Timeline template.HTML
	}{p.Room, body})
}

func TestListDocuments(t *testing.T) {
	p := timelineFixture(1)
	var got, want strings.Builder
	if err := p.priorSingle(&want); err != nil {
		t.Fatal(err)
	}
	if err := p.single(&got, messageViews.Snapshot()); err != nil {
		t.Fatal(err)
	}
	// The shared layout puts head, body and main on separate lines.
	single := strings.Replace(want.String(), "</head><body", "</head>\n<body", 1)
	if got.String() != strings.Replace(single, "><main>", ">\n\t<main>", 1) {
		t.Fatalf("single message changed: %q", got.String())
	}

	const term = `a ?&+#"</h2>`
	for _, tc := range []struct {
		n     int
		query string
	}{{0, ""}, {0, term}, {1, term}, {40, term}} {
		p := roomFixture(tc.n)
		p.Cursor.Search = tc.query
		var recent []chat.Search
		if tc.query != "" {
			recent = []chat.Search{{Query: term}, {Query: "tea"}}
		}
		want.Reset()
		if err := oldDocuments.ExecuteTemplate(&want, "searches", priorSearch{p, recent}); err != nil {
			t.Fatal(err)
		}
		got.Reset()
		if err := p.search(&got, p.Token, recent); err != nil {
			t.Fatal(err)
		}
		checkDocument(t, template.HTML(got.String()), strings.Replace(want.String(), "><main>", ">\n\t<main>", 1), "")
	}
}

func BenchmarkListPages(b *testing.B) {
	single := timelineFixture(1)
	search := priorSearch{roomFixture(40), []chat.Search{{Query: "a & b"}}}
	for _, tc := range []struct {
		name   string
		render func(io.Writer) error
	}{
		{"single/previous", single.priorSingle},
		{"single/typed", func(w io.Writer) error { return single.single(w, messageViews.Snapshot()) }},
		{"search/previous", func(w io.Writer) error { return oldDocuments.ExecuteTemplate(w, "searches", search) }},
		{"search/typed", func(w io.Writer) error { return search.search(w, search.Token, search.Recent) }},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				var out bytes.Buffer
				if err := tc.render(&out); err != nil || out.Len() < 100 {
					b.Fatalf("rendered %d bytes: %v", out.Len(), err)
				}
			}
		})
	}
}

func (p *page) roomHTML(token string) (template.HTML, error) {
	var out strings.Builder
	err := p.renderRoom(&out, messageViews.Snapshot(), token)
	return template.HTML(out.String()), err
}

func editHTML(snapshot *web.ViewSnapshot, m chat.Message, rich template.HTML, token, alert string, frame bool) (template.HTML, error) {
	var out strings.Builder
	err := renderEdit(&out, snapshot, m, rich, token, alert, frame)
	return template.HTML(out.String()), err
}
