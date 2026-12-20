package web_test

import (
	"net/http"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/web/webtest"
)

func signedIn(t testing.TB, app http.Handler, token string) *webtest.Session {
	t.Helper()
	client := webtest.New(t, app, "http://campfire.example")
	client.SetSession(controllers.SessionCookie, token)
	return client
}
