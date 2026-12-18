package web_test

import (
	"database/sql"
	"net/http"
	"testing"

	"github.com/mbriggs/grail/web/webtest"
)

// The authentication generator supplies a real session for resource tests.
var resourceSession func(*testing.T, *sql.DB) *http.Cookie

func signedIn(t testing.TB, app http.Handler, token string) *webtest.Session {
	t.Helper()
	client := webtest.New(t, app, "http://campfire.example")
	client.SetCookie(&http.Cookie{Name: "session_token", Value: token})
	return client
}
