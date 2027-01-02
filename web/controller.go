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
	"unicode/utf8"

	"github.com/mbriggs/grail/internal/deverror"
)

// Controller holds the current request. Embed it by value and initialize
// only dependencies and immutable defaults on the value passed to BindActions.
type Controller struct {
	Request *http.Request
	Query   url.Values // Read-only query parameters at dispatch. Nil for an empty query.
	Views   *ViewSet
	// Assets supplies ImageTag and the other asset helpers.
	Assets *Assets
	// Importmap supplies ImportmapTags. Set it when the app serves scripts.
	Importmap *Importmap
	// Limits counts requests for Limit and LimitBy. cache/memory counts in one
	// process. Use a shared cache to count across several.
	Limits Counter
	// Notice is the message from RedirectWithNotice, on the page it was sent to.
	Notice string
	// Alert is the same for RedirectWithAlert, for something that went wrong.
	Alert string
	// Compress sends private text, HTML and JSON with gzip, if the browser says that the
	// request comes from the same origin or from its user. Set it on a base controller for many
	// pages, and to false in an action or filter whose page shows a secret. Someone who can
	// watch the network and put guesses into such a page learns the secret from the page's
	// size. SensitiveHTML turns it off too.
	Compress bool
	snapshot *ViewSnapshot
	out      *buffer
	received []func()                                 // Uploads to release when the action ends.
	failure  func(http.ResponseWriter, *http.Request) // Writes a 500. Nil is writeFailure.
}

// HeaderWriter lets cookie helpers work with a controller or an HTTP writer.
type HeaderWriter interface {
	Header() http.Header
}

// Header returns the staged response headers during dispatch. Call it again
// after rendering to edit the result from an After or Around filter.
//
// Returning an error discards these headers along with the response, so a
// failed action cannot set a cookie. Middleware can set a header on the
// original writer when error responses need it too.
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

func (c *Controller) setRequest(r *http.Request, query url.Values, out *buffer) (ready bool, rejected error) {
	c.out = out
	c.Request = r
	c.Query = query
	c.takeNotice()
	if c.Views != nil {
		c.snapshot, rejected = c.Views.Latest()
		// A page that ignores the latest edit looks like a working one. The
		// development server can show the error, so refuse it there.
		return c.snapshot != nil && (rejected == nil || !deverror.Active(r.Context())), rejected
	}
	return true, nil
}

// Response writes a buffered HTTP result. Return an error to discard it.
// Use Stream for a large body and a direct handler for upgrades.
type Response func(http.ResponseWriter) error

type requestSetter interface {
	setRequest(*http.Request, url.Values, *buffer) (ready bool, rejected error)
}

type controller interface {
	requestSetter
	currentRequest() *http.Request
	checkpoint(*buffer) func()
	base() *Controller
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

func handler[C any, P controllerPointer[C]](base C, action func(P, context.Context) (Response, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c := base
		controller := P(&c)
		returned, started := false, false
		defer func() {
			if returned {
				return
			}
			current := controller.currentRequest()
			rememberPanicContext(r, current)
			if started || !answersPanics(r) {
				return
			}
			if raised := recover(); raised != nil {
				panicPage(w, r, current, raised)
			}
		}()
		err := dispatch(w, r, controller, action, &started)
		returned = true
		if err != nil {
			//nolint:errorlint // Dispatch returns a failed delivery as it is. Any other error came before it.
			_, sent := err.(*deliveryError)
			respond := controller.base().failure
			if respond == nil {
				respond = writeFailure
			}
			failure(w, r, controller.currentRequest(), err, !sent, respond)
		}
	}
}

func dispatch[P controller](w http.ResponseWriter, r *http.Request, controller P, action func(P, context.Context) (Response, error), started *bool) error {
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
	out.started = started
	out.head = r.Method == http.MethodHead
	defer controller.base().releaseUploads()
	if ready, rejected := controller.setRequest(r, query, out); !ready {
		// A broken development template must not allow an action to commit
		// a change that cannot be rendered.
		if rejected != nil {
			attachCause(out, r, "Template error", rejected)
		}
		out.Header().Set("Cache-Control", "no-store")
		return out.send(ctx, w, RenderText("Fix the template error in the server log, then reload this page.", http.StatusServiceUnavailable))
	}
	if ctx.Value(sensitive{}) == nil {
		out.controller, out.gzip = controller.base(), takesPrivateGzip(r)
	}
	response, err := action(controller, ctx)
	if err != nil {
		return err
	}
	return out.send(ctx, w, releasing(controller.base(), response))
}

// releasing gives up an upload's place before a slow client reads the answer.
func releasing(c *Controller, response Response) Response {
	if response == nil {
		return nil
	}
	return func(w http.ResponseWriter) error {
		defer c.releaseUploads()
		return response(w)
	}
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

// Head returns an empty response, such as 204, with the given final HTTP status.
// Set headers on the controller before returning it. In a before
// filter, returning Head stops the action even though the body is empty.
func Head(status int) Response {
	return func(w http.ResponseWriter) error {
		w.WriteHeader(status)
		return nil
	}
}

// RenderText stages plain UTF-8 text without escaping or adding a newline. For an
// empty response use Head.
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
// like encoded objects. For an empty response use Head.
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
	return &buffer{header: w.Header().Clone(), conn: w}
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
	b.settleNotice()
	if err := b.pack(); err != nil {
		return err
	}
	if b.started != nil {
		*b.started = true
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
	// Its settings apply to the answer. Nil outside dispatch and for SensitiveHTML.
	controller *Controller
	conn       http.ResponseWriter // For deadlines and size limits. Actions never see it.
	err        error
	stream     func(http.ResponseWriter)
	started    *bool // Set once the client may get something, for a later panic.
	header     http.Header
	frozen     http.Header
	body       bytes.Buffer
	status     int
	head       bool
	gzip       bool // The client may get it.
	public     bool
	notice     string // Set-Cookie header that removes a notice once shown.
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
