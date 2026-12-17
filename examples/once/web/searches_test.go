package web_test

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/examples/once/web"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/web/webtest"
)

// Compare the same full page of plain messages through both authenticated
// HTTP paths. Keep the session and CSRF cookie between requests.
func BenchmarkMessagePages(b *testing.B) {
	benchmarkMessagePages(b, 1, 1)
}

// Each iteration is a burst of four requests, as in message_pages.rb.
// The shipped app uses one connection. Compare a wider pool on the same WAL file.
func BenchmarkRichMessagePages(b *testing.B) {
	for _, connections := range []int{1, 4} {
		b.Run(fmt.Sprintf("connections=%d", connections), func(b *testing.B) {
			benchmarkMessagePages(b, 4, connections)
		})
	}
}

func benchmarkMessagePages(b *testing.B, readers, connections int) {
	db, token, _ := twoReaders(b)
	db.SetMaxOpenConns(connections)
	db.SetMaxIdleConns(connections)
	ctx := b.Context()
	room, err := (domain.RoomChange{Type: domain.Closed, Name: "All Talk", Users: []int64{1, 2}}).Save(ctx, db, 1, 0)
	if err != nil {
		b.Fatal(err)
	}
	for i := range 40 {
		draft := domain.Draft{Body: fmt.Sprintf("Grailrender post %d", i)}
		if readers > 1 {
			draft.Body = "<p>" + draft.Body + " <strong>ready</strong> &amp; <em>checked</em></p><ul><li>Ship</li><li>Verify</li></ul>"
		}
		if _, err := draft.Publish(ctx, db, room.ID, 1, web.RenderRemoval()); err != nil {
			b.Fatal(err)
		}
	}
	app, err := web.Routes(db)
	if err != nil {
		b.Fatal(err)
	}
	for _, path := range []string{fmt.Sprintf("/rooms/%d", room.ID), "/searches?q=Grailrender"} {
		b.Run(path, func(b *testing.B) {
			clients := make([]*webtest.Session, readers)
			for i := range clients {
				client := webtest.New(b, app, "http://campfire.example")
				client.SetCookie(&http.Cookie{Name: "session_token", Value: token})
				webtest.Token(b, client.Get(path, 200))
				clients[i] = client
			}
			pages := make([]*httptest.ResponseRecorder, readers)
			b.ReportAllocs()
			for b.Loop() {
				var group sync.WaitGroup
				for i := 1; i < readers; i++ {
					group.Go(func() { pages[i] = clients[i].Get(path, 200) })
				}
				pages[0] = clients[0].Get(path, 200)
				group.Wait()
				for _, page := range pages {
					if n := bytes.Count(page.Body.Bytes(), []byte("Grailrender post ")); n != 40 {
						b.Fatalf("rendered %d messages", n)
					}
					if readers > 1 && bytes.Count(page.Body.Bytes(), []byte("<strong>ready</strong>")) != 40 {
						b.Fatal("missing rich text")
					}
				}
			}
			b.ReportMetric(float64(pages[0].Body.Len()), "bytes/page")
		})
	}
}

func TestSearches(t *testing.T) {
	db, _, token := twoReaders(t)
	ctx := t.Context()
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	reader := webtest.New(t, app, "http://campfire.example")
	reader.Get("/searches", 302)
	reader.SetCookie(&http.Cookie{Name: "session_token", Value: token})
	page := reader.Get("/searches", 200)
	csrf := webtest.Token(t, page)
	if _, err := (domain.Draft{Body: "Salt and pepper"}).Publish(ctx, db, 1, 1, web.RenderRemoval()); err != nil {
		t.Fatal(err)
	}
	const query = "/searches?q=salt+AND"
	result := reader.Get(query, 200)
	if !strings.Contains(result.Body.String(), "Salt and pepper") || result.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(result.Header(), result.Body.String())
	}
	// The same signed-in user can open these pages with a different
	// browser cookie jar. Neither page may replay the first jar's token.
	other := webtest.New(t, app, "http://campfire.example")
	other.SetCookie(&http.Cookie{Name: "session_token", Value: token})
	for _, path := range []string{"/rooms/1", query} {
		first := webtest.Token(t, reader.Get(path, 200))
		second := webtest.Token(t, other.Get(path, 200))
		other.Post("/searches", url.Values{"authenticity_token": {first}, "q": {"salt"}}, 403)
		other.Post("/searches", url.Values{"authenticity_token": {second}, "q": {"a", "b"}}, 400)
	}
	if recent, err := domain.RecentSearches(ctx, db, 2); err != nil || len(recent) != 0 {
		t.Fatal(recent, err)
	}
	reader.Post("/searches", url.Values{"q": {"salt"}}, 403)
	reader.Post("/searches", url.Values{"q": {"a", "b"}, "authenticity_token": {csrf}}, 400)
	save := reader.Post("/searches", url.Values{"q": {"salt—AND"}, "authenticity_token": {csrf}}, 302)
	if save.Header().Get("Location") != query {
		t.Fatal(save.Header())
	}
	if _, err := db.Exec("DELETE FROM memberships WHERE user_id=2 AND room_id=1"); err != nil {
		t.Fatal(err)
	}
	reader.Get("/rooms/1", 404)
	req := httptest.NewRequest("GET", query, nil)
	req.Header.Set("If-None-Match", "*")
	fresh := reader.Do(req, 200)
	if strings.Contains(fresh.Body.String(), "Salt and pepper") || !strings.Contains(fresh.Body.String(), "Clear recent searches") {
		t.Fatal(fresh.Body.String())
	}
	reader.Post("/searches/clear", url.Values{"_method": {"DELETE"}, "authenticity_token": {webtest.Token(t, fresh)}}, 302)
	if recent, err := domain.RecentSearches(ctx, db, 2); err != nil || len(recent) != 0 {
		t.Fatal(recent, err)
	}
}

func TestBrowserSearch(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, admin, reader := twoReaders(t)
	ctx := t.Context()
	room, err := (domain.RoomChange{Type: domain.Closed, Name: "Private", Users: []int64{1, 2}}).Save(ctx, db, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 12 {
		if _, err := (domain.Draft{Body: fmt.Sprintf("Salt and pepper %d", i)}).Publish(ctx, db, room.ID, 1, web.RenderRemoval()); err != nil {
			t.Fatal(err)
		}
	}
	// Toronto midnight falls one minute after the first post. The next
	// two intervals bracket Once's inclusive five-minute grouping rule.
	if _, err := db.ExecContext(ctx, `UPDATE messages SET created_at=(unixepoch('2030-01-02 04:59:00')+
 CASE id WHEN 1 THEN 0 WHEN 2 THEN 60 WHEN 3 THEN 360 ELSE 661+(id-4)*60 END)*1000000`); err != nil {
		t.Fatal(err)
	}
	runRoomBrowser(t, db, "search", admin, reader, fmt.Sprint(room.ID))
}
