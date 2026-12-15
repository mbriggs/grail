package web

import (
	"crypto/rand"
	"net/http"
	"time"

	"grail/record"
	"grail/web"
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
	notices, err := web.NewFlashStore[notice]("store_flash", time.Minute, keys...)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	root := http.NewServeMux()
	root.HandleFunc("GET /store.css", stylesheet)
	const collection = "products"
	products := productsController{DB: db, notices: notices, Paths: "/" + collection}
	mux.Handle("GET /{$}", http.RedirectHandler(string(products.Paths), http.StatusSeeOther))
	product := web.NewRoutes(mux).Resources(collection, "id", web.Actions{
		Index:   web.Action(products, (*productsController).Index),
		New:     web.Action(products, (*productsController).New),
		Create:  web.Action(products, (*productsController).Create),
		Show:    products.member(showProduct.Run),
		Edit:    products.member((*productsController).Edit),
		Update:  products.member((*productsController).Update),
		Destroy: products.member((*productsController).Destroy),
	})
	product.Resources("subscribers", "subscriber", web.Actions{
		Create: products.member((*productsController).Subscribe),
	})
	handleUnsubscribe := web.Action(products, (*productsController).Unsubscribe)
	mux.HandleFunc("GET /unsubscribe/{token}", handleUnsubscribe)
	mux.HandleFunc("POST /unsubscribe/{token}", handleUnsubscribe)
	// grail:resources
	root.Handle("/", web.Forms(web.ReportErrors(mux)))
	return root, nil
}
