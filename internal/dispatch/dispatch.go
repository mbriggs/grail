// Package dispatch exercises request-scoped controllers in the example applications.
package dispatch

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"reflect"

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

// setRequest has a pointer receiver. If the value type already implements
// controller, a promoted method reaches through a pointer (or interface)
// that copying the controller would leave shared between requests.
func checkController[C any]() error {
	t := reflect.TypeFor[C]()
	if t.Implements(reflect.TypeFor[controller]()) {
		return fmt.Errorf("dispatch: %v must embed its controller by value", t)
	}
	return nil
}

// Run takes a fresh controller value. Shared dependencies are shallow copies.
// Middleware owns the outer writer and all headers it set before dispatch.
func Run[C any, P controllerPointer[C]](w http.ResponseWriter, r *http.Request, c C, action func(P, context.Context) (Response, error)) error {
	ctx := r.Context()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := checkController[C](); err != nil {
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
	if out.err != nil {
		return out.err
	}
	if out.status == 0 {
		out.freeze()
	}
	for _, field := range out.frozen {
		w.Header().Add(field.name, field.value)
	}
	if out.status != 0 {
		w.WriteHeader(out.status)
	}
	_, err := out.body.WriteTo(w)
	return err
}

type field struct{ name, value string }

type buffer struct {
	header http.Header
	frozen []field
	err    error
	body   bytes.Buffer
	status int
}

func (b *buffer) Header() http.Header { return b.header }

func (b *buffer) WriteHeader(status int) {
	if b.status != 0 || b.err != nil {
		return
	}
	// Informational responses require direct access to the connection.
	if status < 200 || status > 599 {
		b.err = fmt.Errorf("dispatch: expected a final HTTP status, got %d", status)
		return
	}
	b.status = status
	b.freeze()
}

// The renderer may retain the map or one of its value slices. We only
// need the ordered values for each name when publishing the response.
func (b *buffer) freeze() {
	b.frozen = make([]field, 0, len(b.header))
	for name, values := range b.header {
		for _, value := range values {
			b.frozen = append(b.frozen, field{name, value})
		}
	}
}

func (b *buffer) Write(data []byte) (int, error) {
	b.WriteHeader(http.StatusOK)
	if len(data) > 0 && (b.status == http.StatusNoContent || b.status == http.StatusResetContent || b.status == http.StatusNotModified) {
		b.err = http.ErrBodyNotAllowed
	}
	if b.err != nil {
		return 0, b.err
	}
	return b.body.Write(data)
}

// Must is for actions bound to application-embedded templates at startup.
func Must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
