// Package web routes Store requests to the catalog and subscription controllers.
package web

import (
	"crypto/rand"
	"embed"
	"net/http"
	"time"

	"github.com/mbriggs/grail/examples/store/web/controllers"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/web"
)

//go:embed store.css all:views
var files embed.FS

func Routes(db record.DB) http.Handler {
	key := make([]byte, 32)
	rand.Read(key)
	handler, err := RoutesWithKeys(db, key)
	if err != nil {
		panic(err)
	}
	return handler
}

// RoutesWithKeys shares flash messages across server replicas.
func RoutesWithKeys(db record.DB, keys ...[]byte) (http.Handler, error) {
	notices, err := web.NewFlashStore[string]("store_flash", time.Minute, keys...)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	root := http.NewServeMux()
	root.HandleFunc("GET /store.css", func(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, files, "store.css") })
	const collection = "products"
	app := controllers.New(db, notices, "/"+collection, files)
	mux.Handle("GET /{$}", http.RedirectHandler(string(app.Paths), http.StatusSeeOther))

	products := controllers.ProductsController{ApplicationController: app}
	product := web.NewRoutes(mux).Resources(collection, "id", products.Actions())
	subscribers := controllers.SubscribersController{ApplicationController: app}.Actions()
	product.Resources("subscribers", "subscriber", web.Actions{Create: subscribers.Create})
	mux.HandleFunc("GET /unsubscribe/{token}", subscribers.Show)
	mux.HandleFunc("POST /unsubscribe/{token}", subscribers.Destroy)

	updates := controllers.ProductUpdatesController{DB: db}
	mux.HandleFunc("PATCH /api/products/{id}", updates.Handler())
	// grail:resources
	browser, err := (web.App{Scripts: &web.ScriptPolicy{}}).Handler(mux)
	if err != nil {
		return nil, err
	}
	root.Handle("/", browser)
	return root, nil
}
