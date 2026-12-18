package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/internal/testdb"
)

// Include session, membership, preloads, conditional rendering and publication.
func BenchmarkTimelineRequest(b *testing.B) {
	db := testdb.Postgres(b, os.DirFS("../db/migrate"))
	token, err := chat.FirstRun(b.Context(), db, chat.Registration{Name: "Ada", EmailAddress: "ada@example.org", Password: "test-password"}, chat.Device{IP: "127.0.0.1"})
	if err != nil {
		b.Fatal(err)
	}
	if _, err := db.Exec(b.Context(), "INSERT INTO messages(room_id, creator_id, body) SELECT 1,1,'benchmark-' || i FROM generate_series(1,$1::int) i", chat.PageSize); err != nil {
		b.Fatal(err)
	}
	app := Routes(db)
	for _, status := range []int{200, 304} {
		b.Run(http.StatusText(status), func(b *testing.B) {
			request := func(etag string) *httptest.ResponseRecorder {
				r := httptest.NewRequestWithContext(b.Context(), "GET", "/rooms/1/messages", nil)
				r.AddCookie(&http.Cookie{Name: "session_token", Value: token})
				r.AddCookie(&http.Cookie{Name: "grail_csrf", Value: strings.Repeat("A", 43)})
				if etag != "" {
					r.Header.Set("If-None-Match", etag)
				}
				w := httptest.NewRecorder()
				app.ServeHTTP(w, r)
				return w
			}
			first := request("")
			tag := first.Header().Get("ETag")
			if first.Code != 200 || tag == "" || !strings.Contains(first.Body.String(), "benchmark-1") {
				b.Fatal(first.Code, first.Body)
			}
			var match string
			if status == 304 {
				match = tag
			}
			b.ReportAllocs()
			for b.Loop() {
				w := request(match)
				if w.Code != status || w.Header().Get("ETag") != tag || (w.Body.Len() == 0) != (status == 304) {
					b.Fatal(w.Code, w.Header())
				}
			}
		})
	}
}
