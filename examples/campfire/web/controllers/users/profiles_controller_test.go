package users_test

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/controllers/users"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
	_ "modernc.org/sqlite"
)

// Mount just the two controllers. Exercise the application's real filters
// and layout without importing its router, rooms or socket server.
func profileClient(t *testing.T) (*webtest.Session, string) {
	t.Helper()
	db := testdb.SQLite(t, os.DirFS("../../../db/migrate"))
	token, err := accounts.SetUp(t.Context(), db, accounts.Registration{Name: "Ada Lovelace", Email: "ada@example.org", Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	files := os.DirFS("../..")
	static, err := web.LoadAssets(files, "assets")
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	alerts, err := web.NewFlashStore[controllers.Feedback]("alerts", time.Minute, key)
	if err != nil {
		t.Fatal(err)
	}
	destination, err := web.NewEncryptedCookie[string]("sign_in_destination", key)
	if err != nil {
		t.Fatal(err)
	}
	base := controllers.ApplicationController{DB: db, Assets: static, Alerts: alerts, Destination: destination}
	profiles := users.ProfilesController{ApplicationController: base}.Actions(files)
	avatars := users.AvatarsController{ApplicationController: base, AssetsFS: files}.Actions()
	mux := http.NewServeMux()
	forms := web.FormProtection{SessionCookie: controllers.SessionCookie}
	mux.Handle("GET "+paths.ProfilePath, forms.Handler(profiles.Show))
	mux.HandleFunc("GET "+paths.AvatarPath("{token}"), avatars.Show)
	return webtest.New(t, mux, "http://campfire.example"), token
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
