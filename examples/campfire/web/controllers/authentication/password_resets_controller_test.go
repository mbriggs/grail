package authentication_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/controllers/authentication"
	"github.com/mbriggs/grail/examples/campfire/web/internal/controllertest"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestPasswordResetRoutes(t *testing.T) {
	base, files := controllertest.New(t)
	if _, err := accounts.SetUp(t.Context(), base.DB, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret"}); err != nil {
		t.Fatal(err)
	}
	client := func(links accounts.MailLinks) *webtest.Session {
		mux := http.NewServeMux()
		authentication.Register(web.NewRoutes(mux), files, authentication.AccessController{ApplicationController: base, MailLinks: links})
		forms := web.FormProtection{SessionCookie: controllers.SessionCookie}
		return webtest.New(t, forms.Handler(mux), "https://campfire.example")
	}

	disabled := client(accounts.MailLinks{})
	if strings.Contains(disabled.Get(paths.SignIn, 200).Body.String(), paths.NewReset) {
		t.Error("sign-in offers password recovery without mail")
	}
	disabled.Get(paths.NewReset, 404)

	links, err := accounts.NewMailLinks(strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	enabled := client(links)
	if !strings.Contains(enabled.Get(paths.SignIn, 200).Body.String(), paths.NewReset) {
		t.Error("missing password recovery link")
	}
	enabled.Post(paths.ResetPath, url.Values{
		"authenticity_token": {enabled.GetToken(paths.NewReset)},
		"email_address":      {"unknown@example.org"},
	}, 302)
	if !strings.Contains(enabled.Get(paths.NewReset, 200).Body.String(), "Check your email") {
		t.Error("missing confirmation for an unknown address")
	}
}
