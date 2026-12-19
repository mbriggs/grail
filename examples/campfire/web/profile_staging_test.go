package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

// Fail after the real profile, including the private transfer link, renders.
type profileProbe struct {
	ProfilesController
	staged *int
}

func (*profileProbe) Filters() web.Filters[*profileProbe] {
	return web.Filters[*profileProbe]{{After: func(c *profileProbe, _ context.Context) error {
		if c.Request.URL.RawQuery == "fail" {
			if err := sessionCookie.Set(c, c.Request, "discarded"); err != nil {
				return err
			}
			*c.staged = len(c.Header().Values("Set-Cookie"))
			return errors.New("after profile render")
		}
		return nil
	}}}
}

func TestProfileStaging(t *testing.T) {
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	token, err := accounts.SetUp(t.Context(), db, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	alerts, err := web.NewFlashStore[feedback]("alerts", time.Minute, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	show := web.Page("users/profiles/show", (*ProfilesController).Show)
	var staged int
	probe := profileProbe{staged: &staged}
	probe.Assets, err = staticAssets()
	if err != nil {
		t.Fatal(err)
	}
	probe.DB, probe.Alerts, probe.Views = db, alerts, loadViews(show)
	actions := web.BindActions(probe, web.Methods[*profileProbe]{Show: func(c *profileProbe, ctx context.Context) (web.Response, error) {
		return show.Run(&c.ProfilesController, ctx)
	}})
	forms := web.FormProtection{SessionCookie: sessionCookie}
	client := webtest.New(t, forms.Handler(actions.Show), "http://campfire.example")
	client.SetCookie(&http.Cookie{Name: "session_token", Value: token, Path: "/"})
	// Establish the middleware's CSRF cookie before staging a rotation.
	client.Get(profilePath, 200)
	seed := httptest.NewRecorder()
	if err := alerts.Redirect(httptest.NewRequest("GET", profilePath, nil), profilePath, 302, feedback{Notice: "Saved profile"})(seed); err != nil {
		t.Fatal(err)
	}
	for _, cookie := range seed.Result().Cookies() {
		client.SetCookie(cookie)
	}

	failed := client.Get(profilePath+"?fail", 500)
	if staged != 3 {
		t.Fatalf("staged %d cookies, want flash deletion, CSRF and session", staged)
	}
	if len(failed.Result().Cookies()) != 0 || strings.Contains(failed.Body.String(), "ada@example.org") || strings.Contains(failed.Body.String(), "/session/transfers/") {
		t.Fatal("published failed profile")
	}
	page := client.Get(profilePath, 200).Body.String()
	if !strings.Contains(page, "ada@example.org") || !strings.Contains(page, "/session/transfers/") || !strings.Contains(page, "Saved profile") {
		t.Fatal("lost session, transfer link or pending notice")
	}
	if strings.Contains(client.Get(profilePath, 200).Body.String(), "Saved profile") {
		t.Fatal("notice survived successful response")
	}
}
