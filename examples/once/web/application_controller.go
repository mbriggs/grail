package web

import (
	"embed"
	"io/fs"
	"log"
	"net/http"
	"os"

	"database/sql"
	"github.com/mbriggs/grail/web"
)

type ApplicationHelper struct{}

type ApplicationController struct {
	web.Controller
	ApplicationHelper
	web.Paths
	DB      *sql.DB
	UserID  int64
	Heading string
}

// Negotiate before dispatch so a rejected write cannot reach the action.
func htmlOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Accept")
		if web.Negotiate(r, web.HTML) == "" {
			w.WriteHeader(http.StatusNotAcceptable)
			return
		}
		next(w, r)
	}
}

//go:embed templates/*/*.html.grail
var files embed.FS

func loadViews(entries ...web.ViewBinding) *web.ViewSet {
	if os.Getenv("GRAIL_RELOAD_VIEWS") == "1" {
		views, err := web.LoadDevelopmentViews(os.DirFS("web/templates"), func(err error) { log.Printf("view reload: %v", err) }, entries...)
		if err != nil {
			panic(err)
		}
		return views
	}
	root, err := fs.Sub(files, "templates")
	if err != nil {
		panic(err)
	}
	views, err := web.LoadViews(root, entries...)
	if err != nil {
		panic(err)
	}
	return views
}
