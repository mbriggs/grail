// Package dispatch exercises request-scoped controllers in the example applications.
package dispatch

import (
	"bytes"
	"context"
	"fmt"
	"net/http"

	"grail/internal/view"
)

type Controller struct {
	Request *http.Request
}

func (c *Controller) setRequest(r *http.Request) { c.Request = r }

type Response func(http.ResponseWriter) error

// Page infers a view binding from a method expression. Only the template
// path is a string. Renaming or changing the action is checked by Go.
type Page[C, D any] struct {
	view.Entry[*C, D]
	action func(*C, context.Context) (D, error)
	render func(*C, http.ResponseWriter, view.Entry[*C, D], D) error
}

func Implicit[C, D any](path string, action func(*C, context.Context) (D, error), render func(*C, http.ResponseWriter, view.Entry[*C, D], D) error) Page[C, D] {
	return Page[C, D]{view.Entry[*C, D](path), action, render}
}

func (p Page[C, D]) Run(c *C, ctx context.Context) (Response, error) {
	data, err := p.action(c, ctx)
	if err != nil {
		return nil, err
	}
	return func(w http.ResponseWriter) error { return p.render(c, w, p.Entry, data) }, nil
}

// Run takes a fresh controller value. Shared dependencies are shallow copies.
// Middleware owns the outer writer and all headers it set before dispatch.
func Run[C any, P interface {
	*C
	setRequest(*http.Request)
}](w http.ResponseWriter, r *http.Request, c C, action func(P, context.Context) (Response, error)) error {
	ctx := r.Context()
	if err := ctx.Err(); err != nil {
		return err
	}
	controller := P(&c)
	controller.setRequest(r)
	response, err := action(controller, ctx)
	if err != nil {
		return err
	}
	return Send(ctx, w, response)
}

func Send(ctx context.Context, w http.ResponseWriter, response Response) error {
	if response == nil {
		return fmt.Errorf("dispatch: missing response")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	out := &buffer{header: make(http.Header)}
	if err := response(out); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	for key, values := range out.header {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	if out.status != 0 {
		w.WriteHeader(out.status)
	}
	_, err := out.body.WriteTo(w)
	return err
}

type buffer struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func (b *buffer) Header() http.Header { return b.header }

func (b *buffer) WriteHeader(status int) {
	if b.status == 0 {
		b.status = status
	}
}

func (b *buffer) Write(data []byte) (int, error) {
	b.WriteHeader(http.StatusOK)
	return b.body.Write(data)
}

// Must is for actions bound to application-embedded templates at startup.
func Must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
