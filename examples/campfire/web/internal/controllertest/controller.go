// Package controllertest sets up isolated Campfire browser controllers.
package controllertest

import (
	"os"
	"testing"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/examples/campfire/db"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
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
	key := make([]byte, 32)
	alerts, err := web.NewFlashStore[controllers.Feedback]("alerts", time.Minute, key)
	if err != nil {
		t.Fatal(err)
	}
	destination, err := web.NewEncryptedCookie[string]("sign_in_destination", key)
	if err != nil {
		t.Fatal(err)
	}
	return controllers.ApplicationController{
		DB: db, Files: files, Assets: static,
		Alerts: alerts, Destination: destination,
		Limits: cache.NewMemoryCounters(1 << 20),
	}
}
