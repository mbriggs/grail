package web_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/examples/once/web"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/web/webtest"
)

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
