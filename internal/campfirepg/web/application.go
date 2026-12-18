package web

import (
	"context"
	"io/fs"
	"net/http"

	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/web"
)

// ApplicationController requires a session unless a controller explicitly
// exempts a public action. Each request gets its own copy.
type ApplicationController struct {
	web.Controller
	web.ViewContent
	app     *app
	session chat.Session
}

func (*ApplicationController) Filters() web.Filters[*ApplicationController] {
	return web.Filters[*ApplicationController]{{Name: "session", Before: (*ApplicationController).requireSession}}
}

func (c *ApplicationController) requireSession(context.Context) (web.Response, error) {
	s, halt, err := c.app.resume(c.Request)
	c.session = s
	return halt, err
}

func (c *ApplicationController) Asset(name string) (string, error) { return publicAssets.Path(name) }

func viewTemplates() fs.FS {
	root, err := fs.Sub(files, "templates")
	if err != nil {
		panic(err)
	}
	return root
}

func errorResponse(status int, message string) web.Response {
	return func(w http.ResponseWriter) error {
		http.Error(w, message, status)
		return nil
	}
}

func badRequest(message string) web.Response { return errorResponse(http.StatusBadRequest, message) }
