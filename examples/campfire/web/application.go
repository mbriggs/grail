package web

import (
	"database/sql"
	"embed"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cache"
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
	key, err := keys.GenerateKey("campfire flash", 32)
	if err != nil {
		return nil, err
	}
	alerts, err := web.NewFlashStore[controllers.Feedback]("alerts", 5*time.Minute, key)
	if err != nil {
		return nil, err
	}
	returnKey, err := keys.GenerateKey("campfire sign-in destination", 32)
	if err != nil {
		return nil, err
	}
	destination, err := web.NewEncryptedCookie[string]("sign_in_destination", returnKey)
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
	sockets := channels.NewServer(db, names, controllers.SessionCookie)
	config, err := settings.Load()
	if err != nil {
		return nil, err
	}
	revision := os.Getenv("GIT_REVISION")
	base := controllers.ApplicationController{
		DB:          db,
		Files:       files,
		Assets:      static,
		Alerts:      alerts,
		Destination: destination,
		Limits:      cache.NewMemoryCounters(1 << 20),
		Version:     appVersion(os.Getenv("APP_VERSION"), revision),
		Revision:    revision,
		Upgrade:     web.MustLoadApplicationViews(files, web.WithLayout(controllers.UpgradePage, "layouts/application")),
	}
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
	return &Application{r.handler(base, sockets), sockets}, nil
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
