// Package controllertest sets up isolated Campfire browser controllers.
package controllertest

import (
	"net/http"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/db"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
	_ "modernc.org/sqlite"
)

// New builds the application controller for an isolated feature test.
func New(t testing.TB) controllers.ApplicationController {
	t.Helper()
	db := testdb.SQLite(t, database.Migrations)
	files := webtest.Files(t)
	static, err := web.LoadAssets(files, "assets")
	if err != nil {
		t.Fatal(err)
	}
	keys, err := signed.NewKeyGenerator(make([]byte, 32), signed.KeyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	base, err := controllers.NewApplicationController(db, files, static, keys)
	if err != nil {
		t.Fatal(err)
	}
	return base
}

// Routes applies Campfire's form protection to a feature's browser routes.
// Register direct endpoints such as public images on the returned mux.
func Routes() (web.Routes, *http.ServeMux) {
	browser, mux := http.NewServeMux(), http.NewServeMux()
	forms := web.FormProtection{SessionCookie: controllers.SessionCookie}
	mux.Handle("/", forms.Handler(browser))
	return web.NewRoutes(browser), mux
}
