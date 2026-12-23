package web

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/controllers/users"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

// Fail after the real profile, including the private transfer link, renders.
type profileProbe struct {
	staged *int
	users.ProfilesController
}

func (*profileProbe) Filters() web.Filters[*profileProbe] {
	return web.Filters[*profileProbe]{{After: func(c *profileProbe, _ context.Context) error {
		if c.Request.URL.RawQuery == "fail" {
			if err := controllers.SessionCookie.Set(c, c.Request, "discarded"); err != nil {
				return err
			}
			*c.staged = len(c.Header().Values("Set-Cookie"))
			return errors.New("after profile render")
		}
		return nil
	}}}
}

func TestProfileStaging(t *testing.T) {
	t.Parallel()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	token, err := accounts.SetUp(t.Context(), records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	alerts, err := web.NewFlashStore[controllers.Feedback]("alerts", time.Minute, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	show := users.ProfileView.WithLayout("application")
	var staged int
	probe := profileProbe{staged: &staged}
	probe.Assets, err = staticAssets()
	if err != nil {
		t.Fatal(err)
	}
	probe.DB, probe.Alerts, probe.Views = records, alerts, web.MustLoadApplicationViews(files, "", show)
	actions := web.BindActions(probe, web.Methods[*profileProbe]{Show: func(c *profileProbe, ctx context.Context) (web.Response, error) {
		return c.Show(ctx)
	}})
	forms := web.FormProtection{SessionCookie: controllers.SessionCookie}
	client := webtest.New(t, forms.Handler(actions.Show), "http://campfire.example")
	client.SetSession(controllers.SessionCookie, token)
	// Establish the middleware's CSRF cookie before staging a rotation.
	client.Get(paths.ProfilePath, 200)
	seed := httptest.NewRecorder()
	if err := alerts.Redirect(httptest.NewRequestWithContext(t.Context(), "GET", paths.ProfilePath, nil), paths.ProfilePath, 302, controllers.Feedback{Notice: "Saved profile"})(seed); err != nil {
		t.Fatal(err)
	}
	for _, cookie := range seed.Result().Cookies() {
		client.SetCookie(cookie)
	}

	failed := client.Get(paths.ProfilePath+"?fail", 500)
	if staged != 3 {
		t.Fatalf("staged %d cookies, want flash deletion, CSRF and session", staged)
	}
	if len(failed.Result().Cookies()) != 0 || strings.Contains(failed.Body.String(), "ada@example.org") || strings.Contains(failed.Body.String(), "/session/transfers/") {
		t.Fatal("published failed profile")
	}
	page := client.Get(paths.ProfilePath, 200).Body.String()
	if !strings.Contains(page, "ada@example.org") || !strings.Contains(page, "/session/transfers/") || !strings.Contains(page, "Saved profile") {
		t.Fatal("lost session, transfer link or pending notice")
	}
	if strings.Contains(client.Get(paths.ProfilePath, 200).Body.String(), "Saved profile") {
		t.Fatal("notice survived successful response")
	}
}
