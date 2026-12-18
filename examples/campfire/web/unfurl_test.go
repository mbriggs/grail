package web_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestUnfurlLink(t *testing.T) {
	db, token, _ := twoReaders(t)
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, app, "http://campfire.example")
	csrf := webtest.Token(t, client.Get("/session/new", 200))
	const path = "/unfurl_link"
	send := func(body string, status int) {
		t.Helper()
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", csrf)
		client.Do(req, status)
	}
	send("{}", 303)
	client.SetCookie(&http.Cookie{Name: "session_token", Value: token})
	csrf = webtest.Token(t, client.Get("/users/me/profile", 200))
	for _, body := range []string{"{}", `{"url":" "}`, `{"url":1}`, `{"url":null}`, `{"url":"a\u0000b"}`, `{"url":"a","url":"b"}`, `{"url":"a"}{}`} {
		send(body, 400)
	}
	send(`{"url":"http://127.0.0.1/"}`, 204)
	client.Post(path, url.Values{"authenticity_token": {csrf}, "url": {"file:///tmp/x"}}, 204)
}
