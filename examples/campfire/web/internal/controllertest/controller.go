// Package controllertest sets up isolated Campfire browser controllers.
package controllertest

import (
	"os"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/db"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web"
	_ "modernc.org/sqlite"
)

// New runs from a feature package under web/controllers.
func New(t testing.TB) controllers.ApplicationController {
	t.Helper()
	db := testdb.SQLite(t, database.Migrations)
	files := os.DirFS("../..")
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
