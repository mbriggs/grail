package web

import (
	"crypto/rand"
	"net/http"
	"time"

	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/web"
)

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
	root.HandleFunc("GET /store.css", stylesheet)
	const collection = "products"
	products := productsController{DB: db, notices: notices, Paths: "/" + collection}
	mux.Handle("GET /{$}", http.RedirectHandler(string(products.Paths), http.StatusSeeOther))
	actions := products.actions()
	mux.HandleFunc("PATCH /api/products/{id}", actions.Custom("Patch"))
	product := web.NewRoutes(mux).Resources(collection, "id", actions)
	product.Resources("subscribers", "subscriber", web.Actions{Create: actions.Custom("Subscribe")})
	handleUnsubscribe := actions.Custom("Unsubscribe")
	mux.HandleFunc("GET /unsubscribe/{token}", handleUnsubscribe)
	mux.HandleFunc("POST /unsubscribe/{token}", handleUnsubscribe)
	// grail:resources
	root.Handle("/", web.Forms(web.ReportErrors(web.ScriptPolicy{}.Handler(mux))))
	return root, nil
}
