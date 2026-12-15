package web

import (
	"context"
	"errors"
	"io/fs"
	"net/http"

	"grail/internal/view"
)

// View is a typed entry for a standalone render or a helper called from Go.
// Its path includes the format and handler, for example products/_card.html.grail.
type View[C, D any] = view.Entry[C, D]
type ViewSet = view.Set
type ViewSnapshot = view.Snapshot
type ViewBinding = view.Binding

// LoadViews validates every entry, its literal partials and its layout.
// Set Controller.Views on the prototype before registering handlers.
func LoadViews(files fs.FS, entries ...ViewBinding) (*ViewSet, error) {
	return view.Load(files, entries...)
}

// ViewSnapshot returns the revision pinned before the action started.
// Use it for calls from helpers into standalone entries.
func (c *Controller) ViewSnapshot() *ViewSnapshot { return c.snapshot }

// PageAction binds an action to its validated HTML page.
type PageAction[P controller, D any] struct {
	view.Page
	name   string
	action func(P, context.Context) (D, error)
}

// Page infers a view's data type from the action. Pass the result to
// LoadViews and bind its Run method with Action.
func Page[C, D any, P controllerPointer[C]](name string, action func(P, context.Context) (D, error)) PageAction[P, D] {
	entry := View[*C, D](view.HTMLName(name))
	binding := view.WithLayout(entry, ".", func(lookup func(string) error) (string, error) {
		return view.ControllerLayout[C, Controller](lookup, "", "")
	})
	return PageAction[P, D]{binding, name, action}
}

// Run calls the action and renders its successful result with status 200.
func (p PageAction[P, D]) Run(c P, ctx context.Context) (Response, error) {
	data, err := p.action(c, ctx)
	if err != nil {
		return nil, err
	}
	return Render(c, p.name, data, http.StatusOK), nil
}

// Render selects an already declared page without invoking its action.
// A wrong target, controller or data type fails before Send commits.
func Render(c controller, name string, data any, status int) Response {
	snapshot := c.ViewSnapshot()
	return func(w http.ResponseWriter) error {
		if snapshot == nil {
			return errors.New("web: no views for this request")
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		return snapshot.Execute(w, view.HTMLName(name), c, data)
	}
}
