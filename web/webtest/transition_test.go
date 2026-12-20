package webtest_test

import (
	"net/http"
	"testing"

	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestSessionTransition(t *testing.T) {
	const login web.SessionCookie = "shop_session"
	for _, scheme := range []string{"http", "https"} {
		t.Run(scheme, func(t *testing.T) {
			var want string
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if got := login.Token(r); got != want {
					t.Fatalf("got %q, want %q", got, want)
				}
				if want == "" && len(r.Cookies()) != 0 {
					t.Fatal("unexpected cookie after sign-out")
				}
				w.WriteHeader(http.StatusNoContent)
			})
			forms := web.FormProtection{SessionCookie: login}
			client := webtest.New(t, forms.Handler(handler), scheme+"://shop.example")
			client.Get("/products/1", http.StatusNoContent)
			for _, want = range []string{"alice", "bob", ""} {
				client.SetSession(login, want)
				page := client.Get("/products/1", http.StatusNoContent)
				if len(page.Result().Cookies()) != 1 {
					t.Fatal("form protection did not issue a fresh secret after the session change")
				}
			}
		})
	}
}
