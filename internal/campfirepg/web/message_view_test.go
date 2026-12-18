package web

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/view"
	"github.com/mbriggs/grail/web"
)

func timelineFixture(n int) *page {
	p := &page{Room: chat.Room{ID: 3}}
	p.Viewer = chat.User{ID: 7, Name: "A <B>", PasswordDigest: "PRIVATE", EmailAddress: "private@example.org"}
	p.Images = emojiImages{":wave:": 42}
	for i := range n {
		m := chat.Message{ID: int64(i + 1), RoomID: 3, CreatorID: 7, Creator: &p.Viewer, Boosts: []chat.Boost{}, Body: "hello <all>", CreatedAt: time.Unix(100, 0).UTC()}
		p.Messages = append(p.Messages, m)
	}
	return p
}

// Rebuild every room binding from the embedded files. The process and
// reflection caches are warm, the template set is new each iteration.
func BenchmarkMessageViewLoad(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		if _, err := loadMessageViews(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkMessageViews(b *testing.B) {
	for _, kind := range []string{"editable", "shared", "miss"} {
		b.Run(kind, func(b *testing.B) {
			p := timelineFixture(40)
			if kind != "editable" {
				author := p.Viewer
				for i := range p.Messages {
					p.Messages[i].Creator = &author
				}
				p.Viewer = chat.User{ID: 8}
			}
			for b.Loop() {
				if kind == "miss" {
					for i := range p.Messages {
						p.Messages[i].ID += int64(len(p.Messages))
					}
				}
				var out strings.Builder
				if err := oldDocuments.ExecuteTemplate(&out, "timeline", p); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
	p := timelineFixture(1)
	b.Run("broadcast", func(b *testing.B) {
		for b.Loop() {
			if _, err := renderChange(context.Background(), messageViews.Snapshot(), nil, nil, "append", 1, p.Messages[0]); err != nil {
				b.Fatal(err)
			}
		}
	})
}

var oldMessages = template.Must(template.New("prior").Funcs(template.FuncMap{
	"audioFile": ApplicationHelper{}.AudioFile,
}).ParseFiles("testdata/message_views.html"))

type priorPage struct{ *page }
type priorCard struct {
	chat.Message
	Anchor, Editable bool
	Images           emojiImages
}

func (p priorPage) Article(m chat.Message) priorCard {
	return priorCard{m, m.ID == p.Anchor, m.ManagedBy(p.Viewer), p.Images}
}
func (c priorCard) BodyMarkup() template.HTML { return c.Images.bodyMarkup(c.Message) }

func TestMessageViewParity(t *testing.T) {
	run := testcases.Expect(t, 256+32)
	representations := map[string]string{}
	for mask := range 512 {
		// Empty timelines have no boost, audio or preview variants.
		if mask&1 == 0 && mask >= 64 {
			continue
		}
		run(fmt.Sprintf("%09b", mask), func(t *testing.T) {
			p := timelineFixture(mask & 1)
			if mask&2 != 0 {
				p.Anchor = 1
			}
			if mask&4 != 0 {
				p.Cursor.Search = "a & +#?"
			}
			if mask&8 != 0 {
				p.Older = 2
				p.Cursor.Before = 4
			}
			if mask&16 != 0 {
				p.Newer = 5
				p.Cursor.After = 1
			}
			p.Unread = map[int64]bool{3: mask&32 != 0}
			if len(p.Messages) > 0 {
				m := &p.Messages[0]
				m.ClientMessageID = `x" hidden="true`
				if mask&32 != 0 {
					m.CreatorID = 8
					m.Creator = &chat.User{ID: 8, Name: "Other"}
				}
				if mask&64 != 0 {
					m.Body = ":wave:"
					m.Boosts = []chat.Boost{{ID: 1, BoosterID: 7, Booster: &p.Viewer, Content: ":wave:"}}
				}
				if mask&128 != 0 {
					m.Filename = "x<&.mp3"
					m.ByteSize = 123
				}
				if mask&256 != 0 {
					m.HasPreview = true
					m.Filename = "x<&.jpg"
					m.Body = ""
				}
			}
			var want, got strings.Builder
			if err := oldMessages.ExecuteTemplate(&want, "timeline", priorPage{p}); err != nil {
				t.Fatal(err)
			}
			if err := oldDocuments.ExecuteTemplate(&got, "timeline", p); err != nil {
				t.Fatal(err)
			}
			if want.String() != got.String() {
				t.Fatalf("want %q, got %q", want.String(), got.String())
			}
			w := httptest.NewRecorder()
			if err := p.serveTimeline(w, httptest.NewRequest("GET", "/", nil), messageViews.Snapshot()); err != nil {
				t.Fatal(err)
			}
			tag := w.Header().Get("ETag")
			if w.Code != 200 || tag == "" || w.Body.String() != want.String() {
				t.Fatalf("conditional render: %d %q %q", w.Code, tag, w.Body)
			}
			if prior, ok := representations[tag]; ok && prior != want.String() {
				t.Fatalf("validator %s reused for different bytes", tag)
			}
			representations[tag] = want.String()
		})
	}
}

func TestMessageViewIsolation(t *testing.T) {
	m := timelineFixture(1).Messages[0]
	m.Filename = "a.mp3"
	m.Boosts = []chat.Boost{{ID: 1, BoosterID: 7, Booster: m.Creator, Content: "hi & bye"}}
	for _, tc := range []struct {
		name   string
		viewer chat.User
		edit   bool
	}{
		{"owner", *m.Creator, true}, {"member", chat.User{ID: 8}, false},
		{"admin", chat.User{ID: 9, Role: "administrator", Status: "active"}, true},
		{"inactive", chat.User{ID: 10, Role: "administrator", Status: "inactive"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := timelineFixture(0)
			p.Viewer = tc.viewer
			p.Messages = []chat.Message{m}
			p.Cursor.Search = "query"
			for _, render := range []func() (template.HTML, error){p.Timeline, p.searchDocument} {
				body, err := render()
				if err != nil || strings.Contains(string(body), "/edit") != tc.edit {
					t.Fatalf("%s %v", body, err)
				}
			}
			for _, action := range []string{"append", "replace", "remove"} {
				var want strings.Builder
				if err := oldMessages.ExecuteTemplate(&want, "messageChange", struct {
					Action string
					ID     int64
					Card   priorCard
				}{action, m.ID, priorCard{Message: m}}); err != nil {
					t.Fatal(err)
				}
				got, err := renderChange(t.Context(), messageViews.Snapshot(), nil, nil, action, m.ID, m)
				if err != nil || got != want.String() {
					t.Fatalf("%s want %q got %q %v", action, want.String(), got, err)
				}
				for _, secret := range []string{"/edit", m.Creator.PasswordDigest, m.Creator.EmailAddress, "authenticity_token"} {
					if strings.Contains(got, secret) {
						t.Fatalf("%s exposed %q", action, secret)
					}
				}
			}
		})
	}
}

func TestMessageViewDependencies(t *testing.T) {
	source := fstest.MapFS{}
	for _, name := range []string{"_article", "_file"} {
		path := "templates/" + name + ".html.grail"
		body, err := files.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		source[path] = &fstest.MapFile{Data: body}
	}
	const path = "templates/_file.html.grail"
	original := string(source[path].Data)
	for _, expr := range []string{"view.Viewer.Name", "view.Request", "data.Creator.PasswordDigest", "data.Message", "view.Token()", "view.Title(\"private\")"} {
		source[path].Data = []byte(original + "{{ " + expr + " }}")
		if expr == "view.Viewer.Name" {
			if _, err := view.Load(source, view.Entry[*conversation, messageCard](articleView.Entry)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := view.Load(source, articleView); err == nil || !strings.Contains(err.Error(), "_file.html.grail") {
			t.Errorf("%s: %v", expr, err)
		}
	}
}

func TestMessageMissingPreload(t *testing.T) {
	for _, m := range []chat.Message{
		{Boosts: []chat.Boost{}},
		{Creator: &chat.User{}},
		{Creator: &chat.User{}, Boosts: []chat.Boost{{}}},
	} {
		body, err := renderChange(t.Context(), messageViews.Snapshot(), nil, nil, "append", 1, m)
		if err == nil || body != "" {
			t.Fatalf("%q %v", body, err)
		}
		p := timelineFixture(2)
		p.Messages[1] = m
		p.Cursor.Search = "query"
		for _, render := range []func() (template.HTML, error){p.Timeline, p.searchDocument} {
			if html, err := render(); err == nil || html != "" {
				t.Fatalf("incomplete list rendered %q, error %v", html, err)
			}
		}
	}
}

// No filename means the editor never executes the audio branch. A bad
// edit there must still stop publication of the whole view set.
func TestAttachmentHelperDiagnostics(t *testing.T) {
	const path = "templates/_file.html.grail"
	body, err := files.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const call = "view.AudioFile(data.Filename)"
	source := fstest.MapFS{path: {Data: body}}
	const file view.Entry[ApplicationHelper, messageCard] = path
	set, err := view.Load(source, file)
	if err != nil {
		t.Fatal(err)
	}
	original := set.Snapshot()
	for _, tc := range []struct{ expr, problem string }{
		{"view.IsAudio(data.Filename)", "IsAudio"},
		{"view.AudioFile(data.FileName)", "FileName"},
		{"view.AudioFile(data.ByteSize)", "expects string"},
		{"view.AudioFile()", "argument count"},
	} {
		source[path].Data = []byte(strings.Replace(string(body), call, tc.expr, 1))
		err := set.Reload(source)
		if err == nil || !strings.Contains(err.Error(), path+":2:2:") || !strings.Contains(err.Error(), tc.problem) || set.Snapshot() != original {
			t.Errorf("%s: rejected at wrong site or invalid reload published: %v", tc.expr, err)
		}
	}
	card := messageCard{fileCard: fileCard{Filename: "voice.mp3"}}
	if got, err := file.Render(set.Snapshot(), ApplicationHelper{}, card); err != nil || !strings.Contains(string(got), "<audio ") {
		t.Fatalf("previous template lost: %q, %v", got, err)
	}
}

func TestTimelineTemplateValidators(t *testing.T) {
	p := timelineFixture(1)
	p.Messages[0].Filename = "a.ogg"
	serve := func(s *view.Snapshot, tag string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("If-None-Match", tag)
		if err := p.serveTimeline(w, r, s); err != nil {
			t.Fatal(err)
		}
		got := w.Header().Get("ETag")
		if w.Code != status || got == "" || (status == 304) != (got == tag) || (status == 304) != (w.Body.Len() == 0) {
			t.Fatal(status, w)
		}
		return got
	}
	original := messageViews.Snapshot()
	tag := serve(original, "", 200)
	for _, name := range []string{string(timelineView), string(articleView.Entry), "templates/_file.html.grail"} {
		source := fstest.MapFS{}
		for _, path := range []string{string(timelineView), string(articleView.Entry), "templates/_file.html.grail"} {
			data, err := files.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if path == name {
				data = append(data, "new"...)
			}
			source[path] = &fstest.MapFile{Data: data}
		}
		set, err := view.Load(source, timelineFragment, articleView)
		if err != nil {
			t.Fatal(err)
		}
		changed := serve(set.Snapshot(), tag, 200)
		serve(set.Snapshot(), changed, 304)
		serve(original, tag, 304)
	}
	p.Messages[0].CreatedAt = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	changed := serve(original, tag, 200)
	serve(original, changed, 304)
}

func (p *page) serveTimeline(w http.ResponseWriter, r *http.Request, s *web.ViewSnapshot) error {
	response, err := p.timelineResponse(r, s)
	if err != nil {
		return err
	}
	return web.Send(r.Context(), w, response)
}
