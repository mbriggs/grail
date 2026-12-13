package web

import (
	"crypto/rand"
	"net/http"
	"time"

	"grail/record"
	"grail/web"
)

func Routes(db record.Database) http.Handler {
	key := make([]byte, 32)
	rand.Read(key)
	handler, err := RoutesWithKeys(db, key)
	if err != nil {
		panic(err)
	}
	return handler
}

// RoutesWithKeys shares flash messages across server replicas.
func RoutesWithKeys(db record.Database, keys ...[]byte) (http.Handler, error) {
	notices, err := web.NewFlashStore[notice]("store_flash", time.Minute, keys...)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	root := http.NewServeMux()
	root.HandleFunc("GET /store.css", stylesheet)
	products := Products{DB: db, notices: notices, Paths: "/products"}
	base := string(products.Paths)
	mux.Handle("GET /{$}", http.RedirectHandler(base, http.StatusSeeOther))
	web.Resources(mux, products)
	mux.HandleFunc("POST "+base+"/{id}/subscribers", products.Subscribe)
	mux.HandleFunc("GET /unsubscribe/{token}", products.Unsubscribe)
	mux.HandleFunc("POST /unsubscribe/{token}", products.Unsubscribe)
	// grail:resources
	root.Handle("/", web.Forms(web.ReportErrors(mux)))
	return root, nil
}
