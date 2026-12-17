package web_test

import (
	"bytes"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/once/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestMessageFiles(t *testing.T) {
	db, ada, pat := twoReaders(t)
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	session := func(token string) *webtest.Session {
		s := webtest.New(t, app, "http://campfire.example")
		s.SetCookie(&http.Cookie{Name: "session_token", Value: token})
		return s
	}
	author, reader := session(ada), session(pat)
	token := webtest.Token(t, author.Get("/rooms/1", 200))
	post := func(status int, files ...webtest.File) string {
		t.Helper()
		r := webtest.Multipart(t, "/rooms/1/messages", url.Values{"authenticity_token": {token}}, files...)
		r.Header.Set("Accept", "text/vnd.turbo-stream.html")
		return author.Do(r, status).Body.String()
	}
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	photo, err := os.ReadFile("assets/campfire-icon.png")
	if err != nil {
		t.Fatal(err)
	}
	part := webtest.File{Field: "message[attachment]", Name: "campfire.png", Data: photo}
	post(400, webtest.File{Field: part.Field, Name: "large", Data: make([]byte, (1<<20)+1)})
	post(400, part, part)
	post(400, part, webtest.File{Field: "message[body]", Name: "extra"})
	exec("CREATE TRIGGER fail BEFORE INSERT ON grail_cable_messages BEGIN SELECT RAISE(ABORT,'offline'); END")
	post(500, part)
	var count int
	if err := db.QueryRow("SELECT count(*) FROM message_files").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	exec("DROP TRIGGER fail")
	const path = "/rooms/1/messages/1/attachment"
	const preview = path + "?preview"
	live := post(200, part)
	for _, body := range []string{live, reader.Get("/rooms/1", 200).Body.String(), reader.Get("/rooms/1/messages/1", 200).Body.String()} {
		if !strings.Contains(body, preview) || !strings.Contains(body, "campfire.png") {
			t.Fatal(body)
		}
	}
	if _, err := png.DecodeConfig(reader.Get(preview, 200).Body); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set("Range", "bytes=0-5")
	if got := reader.Do(req, 206); !bytes.Equal(got.Body.Bytes(), photo[:6]) || !strings.Contains(got.Header().Get("Content-Disposition"), "attachment") {
		t.Fatal(got.Header())
	}
	reader.Get("/rooms/2/messages/1/attachment", 404)
	part.Data = []byte("<script>alert(1)</script>")
	if got := post(200, part); strings.Contains(got, "?preview") || strings.Contains(got, "alert(1)") {
		t.Fatal(got)
	}
	const broken = "/rooms/1/messages/2/attachment"
	reader.Get(broken+"?preview", 404)
	if got := reader.Get(broken, 200); got.Header().Get("Content-Type") != "application/octet-stream" || !bytes.Equal(got.Body.Bytes(), part.Data) {
		t.Fatal(got.Header())
	}
	readerToken := webtest.Token(t, reader.Get("/rooms/1", 200))
	exec("DELETE FROM memberships WHERE user_id=2 AND room_id=1")
	reader.Do(webtest.Multipart(t, "/rooms/1/messages", url.Values{"authenticity_token": {readerToken}}, part), 404)
	reader.Get(path, 404)
	reader.Get(preview, 404)
	author.Get(path, 200)
}
