package web_test

import (
	"context"
	"net/http"

	"github.com/mbriggs/grail/internal/view"
	"github.com/mbriggs/grail/web"
)

// Page infers a view binding from a method expression. Only the template
// path is a string. Renaming or changing the action is checked by Go.
type Page[C, D any] struct {
	action func(*C, context.Context) (D, error)
	render func(*C, http.ResponseWriter, view.Entry[*C, D], D) error
	view.Entry[*C, D]
}

func Implicit[C, D any](path string, action func(*C, context.Context) (D, error), render func(*C, http.ResponseWriter, view.Entry[*C, D], D) error) Page[C, D] {
	return Page[C, D]{Entry: view.Entry[*C, D](path), action: action, render: render}
}

func (p Page[C, D]) Run(c *C, ctx context.Context) (web.Response, error) {
	data, err := p.action(c, ctx)
	if err != nil {
		return nil, err
	}
	return func(w http.ResponseWriter) error { return p.render(c, w, p.Entry, data) }, nil
}

// Must is for actions bound to application-embedded templates at startup.
func Must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
