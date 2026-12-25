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

//go:embed assets all:views
var files embed.FS

func Routes(db record.DB) http.Handler {
	handler, err := RoutesWithKeys(db, web.App{})
	if err != nil {
		panic(err)
	}
	return handler
}

// RoutesWithKeys shares flash messages across server replicas.
func RoutesWithKeys(db record.DB, edge web.App, keys ...[]byte) (http.Handler, error) {
	if len(keys) == 0 {
		key := make([]byte, 32)
		rand.Read(key)
		keys = [][]byte{key}
	}
	notices, err := web.NewFlashStore[string]("store_flash", time.Minute, keys...)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	root := http.NewServeMux()
	assets, err := web.LoadAssets(files, "assets")
	if err != nil {
		return nil, err
	}
	root.Handle("GET /assets/{name}", assets)
	// Older pages still request the original unversioned URL.
	root.HandleFunc("GET /store.css", func(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, files, "assets/store.css") })
	const collection = "products"
	var devDir string
	if edge.Env != nil && edge.Env("GRAIL_RELOAD_VIEWS") == "1" {
		devDir = "web/views"
	}
	app := controllers.New(db, notices, "/"+collection, files, devDir)
	app.Assets = assets
	mux.Handle("GET /{$}", http.RedirectHandler(string(app.Paths), http.StatusSeeOther))

	products := controllers.ProductsController{ApplicationController: app}
	product := web.NewRoutes(mux).Resources(collection, "id", products.Actions())
	web.NewRoutes(mux).Resource("stock-count", controllers.StockCountController{ApplicationController: app}.Actions())
	subscribers := controllers.SubscribersController{ApplicationController: app}.Actions()
	product.Resources("subscribers", "subscriber", web.Actions{Create: subscribers.Create})
	mux.HandleFunc("GET /unsubscribe/{token}", subscribers.Show)
	mux.HandleFunc("POST /unsubscribe/{token}", subscribers.Destroy)

	updates := controllers.ProductUpdatesController{DB: db}
	mux.HandleFunc("PATCH /api/products/{id}", updates.Handler())
	// grail:resources
	edge.Public = root
	edge.Scripts = &web.ScriptPolicy{}
	return edge.Handler(mux)
}
