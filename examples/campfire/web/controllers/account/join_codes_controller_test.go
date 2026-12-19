package account_test

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/controllers/account"
	"github.com/mbriggs/grail/examples/campfire/web/internal/controllertest"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestJoinCodeRotation(t *testing.T) {
	ctx := t.Context()
	base, files := controllertest.New(t)
	admin, err := accounts.SetUp(ctx, base.DB, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	code := func() string {
		t.Helper()
		invite, err := accounts.Invitations.Find(ctx, base.DB, 1)
		if err != nil {
			t.Fatal(err)
		}
		return invite.Code
	}
	original := code()
	member, err := (accounts.MailLinks{}).Join(ctx, base.DB, original, "", accounts.Registration{Name: "Sam", Email: "sam@example.org", Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}

	private, public := http.NewServeMux(), http.NewServeMux()
	account.Register(web.NewRoutes(private), public, account.BaseController{ApplicationController: base, Files: files}, web.NewUploadLimit(1), false)
	forms := web.FormProtection{SessionCookie: controllers.SessionCookie}
	public.Handle("/", forms.Handler(private))
	client := webtest.New(t, public, "https://campfire.example")
	if h := client.Get(paths.LogoPath, 200).Header(); h.Get("Set-Cookie") != "" {
		t.Fatal("public logo started a session")
	}
	rotate := func(token, form string, status int) {
		t.Helper()
		client.SetCookie(&http.Cookie{Name: "__Host-session_token", Value: token, Path: "/", Secure: true})
		fields := url.Values{"authenticity_token": {client.GetToken(form)}}
		client.Post("/"+paths.JoinCode, fields, status)
	}
	// Members have no rotation form. Submit with a valid token from the directory.
	rotate(member, "/users/1", 403)
	if code() != original {
		t.Fatal("member changed the join code")
	}
	rotate(admin, paths.EditAccount, 302)
	if code() == original {
		t.Fatal("administrator did not change the join code")
	}
}
