// Package dispatch exercises request-scoped controllers in the example applications.
package dispatch

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"net/http"
	"reflect"
	"strings"
)

type Controller struct {
	Request *http.Request
}

func (c *Controller) setRequest(r *http.Request) { c.Request = r }

type Response func(http.ResponseWriter) error

// Implicit resolves only explicitly registered actions. Bind the method once,
// so requests use ordinary typed calls. The application adapts its layout.
func Implicit[C, D any](name string, pages *template.Template, render func(*C, http.ResponseWriter, string, D) error) (func(*C, context.Context) (Response, error), error) {
	method, ok := reflect.TypeFor[*C]().MethodByName(name)
	if !ok {
		return nil, fmt.Errorf("dispatch: missing action %T.%s", new(C), name)
	}
	action, ok := method.Func.Interface().(func(*C, context.Context) (D, error))
	if !ok {
		return nil, fmt.Errorf("dispatch: invalid action %T.%s for %v", new(C), name, reflect.TypeFor[D]())
	}
	screen := strings.ToLower(name)
	if pages.Lookup(screen) == nil {
		return nil, fmt.Errorf("dispatch: missing view %q for %T.%s", screen, new(C), name)
	}
	return func(c *C, ctx context.Context) (Response, error) {
		data, err := action(c, ctx)
		if err != nil {
			return nil, err
		}
		return func(w http.ResponseWriter) error { return render(c, w, screen, data) }, nil
	}, nil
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
