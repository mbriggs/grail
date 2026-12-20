package web_test

import (
	"net/http"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/web/webtest"
)

// requestCookie models the name and value sent back by an HTTP client.
func requestCookie(name, value string) *http.Cookie {
	// #nosec G124 -- Cookie request headers carry no Set-Cookie attributes.
	return &http.Cookie{Name: name, Value: value}
}

func signedIn(t testing.TB, app http.Handler, token string) *webtest.Session {
	t.Helper()
	client := webtest.New(t, app, "http://campfire.example")
	client.SetSession(controllers.SessionCookie, token)
	return client
}
