package web

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/mbriggs/grail/internal/view"
)

// Controller holds the current request. Embed it by value and initialize
// only dependencies and immutable defaults on the value passed to Action.
type Controller struct {
	Request  *http.Request
	Query    url.Values // Read-only query parameters at dispatch. Nil for an empty query.
	Views    *ViewSet
	snapshot *ViewSnapshot
	out      *buffer
}

// HeaderWriter lets cookie helpers work with a controller or an HTTP writer.
type HeaderWriter interface {
	Header() http.Header
}

// Header returns the staged response headers during dispatch. Call it again
// after rendering to edit the result from an After or Around filter.
func (c *Controller) Header() http.Header {
	if c.out == nil {
		return nil
	}
	if c.out.frozen != nil {
		return c.out.frozen
	}
	return c.out.header
}

func (c *Controller) currentRequest() *http.Request { return c.Request }

func (c *Controller) setRequest(r *http.Request, query url.Values, out *buffer) bool {
	c.out = out
	c.Request = r
	c.Query = query
	if c.Views != nil {
		c.snapshot = c.Views.Snapshot()
		return c.snapshot != nil
	}
	return true
}

// Response writes a buffered HTTP result. Return an error to discard it.
// Use Stream for a large body and a direct handler for upgrades.
type Response func(http.ResponseWriter) error

type requestSetter interface {
	setRequest(*http.Request, url.Values, *buffer) bool
}

type controller interface {
	requestSetter
	currentRequest() *http.Request
	PinnedViews
}
type controllerPointer[C any] interface {
	*C
	controller
}

// A value with setRequest promotes it through a shared pointer or interface.
// Check this method alone since the value can shadow ViewSnapshot.
func checkController[C any]() error {
	t := reflect.TypeFor[C]()
	if t.Implements(reflect.TypeFor[requestSetter]()) {
		return fmt.Errorf("web: %v must embed its controller by value", t)
	}
	return nil
}

// Unnamed handlers must never bypass an inherited filter, even when
// another embedded type hides the promoted Filters method. Dispatch can
// run directly on every request, so cache the check by concrete type.
var plainControllers sync.Map

func plainController[C any]() error {
	t := reflect.TypeFor[C]()
	if _, ok := plainControllers.Load(t); ok {
		return nil
	}
	if err := checkController[C](); err != nil {
		return err
	}
	chain, err := view.ControllerChain(t, reflect.TypeFor[Controller]())
	if err != nil {
		return err
	}
	for _, parent := range chain {
		if _, ok := reflect.PointerTo(parent).MethodByName("Filters"); ok {
			return fmt.Errorf("web: %v declares filters, use BindActions", parent)
		}
	}
	plainControllers.Store(t, true)
	return nil
}

// Action binds a single method on a controller without filters. For
// controllers with filters, use BindActions to name the action at startup.
func Action[C any, P controllerPointer[C]](base C, action func(P, context.Context) (Response, error)) http.HandlerFunc {
	if err := plainController[C](); err != nil {
		panic(err)
	}
	return handler(base, action)
}

func handler[C any, P controllerPointer[C]](base C, action func(P, context.Context) (Response, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c := base
		controller := P(&c)
		returned := false
		defer func() {
			if !returned {
				rememberPanicContext(r, controller.currentRequest())
			}
		}()
		err := dispatch(w, r, controller, action)
		returned = true
		if err != nil {
			failure(w, r, controller.currentRequest(), err)
		}
	}
}

// Dispatch takes a fresh controller value without filters. Middleware
// owns the outer writer and all headers it set before dispatch.
func Dispatch[C any, P controllerPointer[C]](w http.ResponseWriter, r *http.Request, c C, action func(P, context.Context) (Response, error)) error {
	if err := plainController[C](); err != nil {
		return err
	}
	return dispatch(w, r, P(&c), action)
}

func dispatch[P controller](w http.ResponseWriter, r *http.Request, controller P, action func(P, context.Context) (Response, error)) error {
	ctx := r.Context()
	if err := ctx.Err(); err != nil {
		return err
	}
	query, ok := controllerQuery(r.URL.RawQuery)
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		return nil
	}
	out := newBuffer(w)
	out.head = r.Method == http.MethodHead
	if !controller.setRequest(r, query, out) {
		// A broken initial development template must not allow an action
		// to commit a change that cannot be rendered.
		out.Header().Set("Cache-Control", "no-store")
		return out.send(ctx, w, RenderText("Fix the template error in the server log, then reload this page.", http.StatusServiceUnavailable))
	}
	response, err := action(controller, ctx)
	if err != nil {
		return err
	}
	return out.send(ctx, w, response)
}

// URL.Query silently drops malformed pairs. A partial query can turn
// a scoped read into an unfiltered one or hide a key from a filter.
func controllerQuery(raw string) (url.Values, bool) {
	if raw == "" {
		return nil, true
	}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return nil, false
	}
	valid := func(s string) bool { return utf8.ValidString(s) && !strings.ContainsRune(s, 0) }
	for key, items := range values {
		if !valid(key) {
			return nil, false
		}
		for _, item := range items {
			if !valid(item) {
				return nil, false
			}
		}
	}
	return values, true
}

// Head returns an empty response with the given final HTTP status.
// Set headers on the controller before returning it. In a before
// filter, returning Head stops the action even though the body is empty.
func Head(status int) Response {
	return func(w http.ResponseWriter) error {
		w.WriteHeader(status)
		return nil
	}
}

// RenderText stages plain UTF-8 text without escaping or adding a newline.
func RenderText(text string, status int) Response {
	return func(w http.ResponseWriter) error {
		w.Header().Del("Content-Length")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(status)
		_, err := io.WriteString(w, text)
		return err
	}
}

// RenderJSON encodes data with encoding/json/v2 and stages the status,
// headers and body together. Strings are JSON strings, even if they look
// like encoded objects.
func RenderJSON(data any, status int) Response {
	return func(w http.ResponseWriter) error {
		w.Header().Set("Content-Type", JSON)
		w.WriteHeader(status)
		return json.MarshalEncode(jsontext.NewEncoder(w, jsontext.EscapeForHTML(true)), data)
	}
}

// Stream defers writing to the original HTTP writer until the action and
// all filters succeed. Authorize and validate first. The callback runs
// synchronously after Around cleanup and owns the status and body. Acquire
// and release streaming resources inside it. Writes cannot be rolled back.
func Stream(write func(http.ResponseWriter)) Response {
	return func(w http.ResponseWriter) error {
		out, ok := w.(*buffer)
		if !ok || write == nil || out.stream != nil || out.status != 0 {
			return fmt.Errorf("web: stream requires exclusive use of a staged response")
		}
		out.stream = write
		return nil
	}
}

// Send stages headers and body until response succeeds. An error while
// writing the completed body to the client cannot undo committed headers.
func Send(ctx context.Context, w http.ResponseWriter, response Response) error {
	return newBuffer(w).send(ctx, w, response)
}

func newBuffer(w http.ResponseWriter) *buffer {
	// Stage middleware defaults too, so Set, Add and Del behave as they
	// would on the original writer without leaking failed edits.
	return &buffer{header: w.Header().Clone()}
}

func (b *buffer) send(ctx context.Context, w http.ResponseWriter, response Response) error {
	if err := stage(ctx, b, response); err != nil {
		return err
	}
	if b.status == 0 {
		b.frozen = b.header.Clone()
	}
	if b.public && setsCookie(b.frozen) {
		return errPublicCookie
	}
	headers := w.Header()
	clear(headers)
	maps.Copy(headers, b.frozen)
	if b.stream != nil {
		b.stream(w)
		return nil
	}
	if b.head && b.body.Len() > 0 && headers.Get("Content-Length") == "" && headers.Get("Transfer-Encoding") == "" {
		headers.Set("Content-Length", strconv.Itoa(b.body.Len()))
	}
	if b.status != 0 {
		w.WriteHeader(b.status)
	}
	if b.head {
		return nil
	}
	if _, err := b.body.WriteTo(w); err != nil {
		return &deliveryError{err}
	}
	return nil
}

// Only a final write can mark a failure as committed. The same error from
// a renderer still needs a response.
type deliveryError struct{ error }

func (e *deliveryError) Unwrap() error { return e.error }

// Check rendering failures before any success callbacks can run.
func stage(ctx context.Context, w http.ResponseWriter, response Response) error {
	if response == nil {
		return fmt.Errorf("web: missing response")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := response(w); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if out, ok := w.(*buffer); ok {
		return out.err
	}
	return nil
}

type buffer struct {
	err    error
	stream func(http.ResponseWriter)
	header http.Header
	frozen http.Header
	body   bytes.Buffer
	status int
	head   bool
	public bool
}

func (b *buffer) Header() http.Header { return b.header }

func (b *buffer) WriteHeader(status int) {
	if b.status != 0 || b.err != nil {
		return
	}
	if b.stream != nil {
		b.err = fmt.Errorf("web: cannot write a buffered response after Stream")
		return
	}
	// Informational responses require direct access to the connection.
	if status < 200 || status > 599 {
		b.err = fmt.Errorf("web: expected a final HTTP status, got %d", status)
		return
	}
	b.status = status
	b.frozen = b.header.Clone()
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
