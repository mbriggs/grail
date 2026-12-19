package users_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/controllers/users"
	"github.com/mbriggs/grail/examples/campfire/web/internal/controllertest"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

func profileClient(t *testing.T) (*webtest.Session, string) {
	t.Helper()
	base := controllertest.New(t)
	token, err := accounts.SetUp(t.Context(), base.DB, accounts.Registration{Name: "Ada Lovelace", Email: "ada@example.org", Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	private, public := http.NewServeMux(), http.NewServeMux()
	users.Register(web.NewRoutes(private), public, base, nil, false)
	forms := web.FormProtection{SessionCookie: controllers.SessionCookie}
	public.Handle("/", forms.Handler(private))
	return webtest.New(t, public, "http://campfire.example"), token
}

func TestProfileInheritsSession(t *testing.T) {
	client, token := profileClient(t)
	if got := client.Get(paths.ProfilePath, 302).Header().Get("Location"); got != paths.SignIn+"?return_to=%2Fusers%2Fme%2Fprofile" {
		t.Fatal(got)
	}
	client.SetCookie(&http.Cookie{Name: "session_token", Value: token, Path: "/"})
	page := client.Get(paths.ProfilePath, 200).Body.String()
	for _, want := range []string{"<!doctype html>", "Ada Lovelace", "/session/transfers/", "user[avatar]"} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %q", want)
		}
	}
}
