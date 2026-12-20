// Package web serves Campfire pages, forms and live room updates.
package web

import (
	"database/sql"
	"embed"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/boot"
	"github.com/mbriggs/grail/examples/campfire/internal/settings"
	"github.com/mbriggs/grail/examples/campfire/web/channels"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/webpush"
)

//go:embed all:views assets/* service-worker.js
var files embed.FS

// All instances serve the same embedded files. Hash the media catalog once.
var staticAssets = sync.OnceValues(func() (*web.Assets, error) {
	return web.LoadAssets(files, "assets")
})

//go:embed public/404.html
var notFound string

//go:embed public/500.html
var serverError string

type Application struct {
	http.Handler
	Sockets *actioncable.Server
}

func Routes(db *sql.DB) (*Application, error) {
	return application(db, nil)
}

func application(db *sql.DB, lookup accounts.LookupIP) (*Application, error) {
	static, err := staticAssets()
	if err != nil {
		return nil, err
	}
	return applicationWithAssets(db, lookup, static)
}

func applicationWithAssets(db *sql.DB, lookup accounts.LookupIP, static *web.Assets) (*Application, error) {
	keys, err := boot.WebKeys()
	if err != nil {
		return nil, err
	}
	base, err := controllers.NewApplicationController(db, files, static, keys)
	if err != nil {
		return nil, err
	}
	streamKey, err := keys.GenerateKey("campfire room streams", 32)
	if err != nil {
		return nil, err
	}
	names, err := signed.New[int64]("room/messages", streamKey)
	if err != nil {
		return nil, err
	}
	var hub cable.Hub
	sockets := channels.NewServer(db, names, controllers.SessionCookie, &hub)
	config, err := settings.Load()
	if err != nil {
		return nil, err
	}
	revision := os.Getenv("GIT_REVISION")
	base.Version = appVersion(os.Getenv("APP_VERSION"), revision)
	base.Revision = revision
	var pushKey string
	if key := os.Getenv("VAPID_PUBLIC_KEY"); key != "" {
		pushKey, err = webpush.ParsePublicKey(key)
		if err != nil {
			return nil, fmt.Errorf("VAPID_PUBLIC_KEY: %w", err)
		}
	}
	r := routes{
		streams:    names,
		uploads:    web.NewUploadLimit(2),
		pushLookup: lookup,
		mailLinks:  config.MailLinks,
		fileLimit:  config.FileLimit,
		pushKey:    pushKey,
	}
	serve, err := r.handler(base, sockets)
	if err != nil {
		return nil, err
	}
	local := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		serve.ServeHTTP(w, req.WithContext(cable.WithSQLiteHub(req.Context(), &hub)))
	})
	return &Application{local, sockets}, nil
}

func appVersion(version, revision string) string {
	if strings.TrimSpace(version) != "" {
		return version
	}
	if strings.TrimSpace(revision) != "" {
		return revision
	}
	return "0"
}
