package web

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"

	"github.com/mbriggs/grail/internal/view"
)

// View is a typed entry for a standalone render or a helper called from Go.
// Its path includes the format and handler, for example products/_card.html.grail.
type View[C, D any] = view.Entry[C, D]
type ViewSet = view.Set
type ViewSnapshot = view.Snapshot

// PinnedViews is a request controller or an explicit view snapshot.
// Outside a request, take one snapshot for all renders in a job.
type PinnedViews = view.Pinned

type ViewBinding = view.Binding

// ViewHandler translates a registered suffix such as ".html.card" into
// Grail source before type checking and escaping. Pass a value to LoadViews
// or LoadDevelopmentViews. Native files win, followed by registration order.
type ViewHandler = view.Handler

// MustLoadApplicationViews loads the embedded views directory and
// panics on startup errors. With GRAIL_RELOAD_VIEWS=1, grail server
// loads web/views from disk and logs rejected edits. Before the first
// successful compilation, controllers using the set respond with 503.
func MustLoadApplicationViews(files fs.FS, entries ...ViewBinding) *ViewSet {
	var views *ViewSet
	var err error
	if os.Getenv("GRAIL_RELOAD_VIEWS") == "1" {
		views, err = view.WatchApplication(os.DirFS("web/views"), func(err error) {
			slog.Error("view reload: template rejected", "error", err)
		}, entries...)
	} else {
		files, err = fs.Sub(files, "views")
		if err == nil {
			views, err = LoadViews(files, entries...)
		}
	}
	if err != nil {
		panic(err)
	}
	return views
}

// LoadDevelopmentViews checks the files used by this set on each Snapshot,
// including missing layout candidates. A failed edit calls report and keeps
// the last valid snapshot. Startup errors are returned directly.
func LoadDevelopmentViews(files fs.FS, report func(error), entries ...ViewBinding) (*ViewSet, error) {
	return view.LoadDevelopment(files, report, entries...)
}

// LoadViews validates every entry, its literal partials and its layout.
// Set Controller.Views on the prototype before registering handlers.
func LoadViews(files fs.FS, entries ...ViewBinding) (*ViewSet, error) {
	return view.Load(files, entries...)
}

// ViewSnapshot returns the revision pinned before the action started.
// Pass the controller directly to Renderer, standalone entries and fragments.
func (c *Controller) ViewSnapshot() *ViewSnapshot { return c.snapshot }

// PageAction binds an action to its validated HTML page.
type PageAction[P controller, D any] struct {
	view.Page
	action  func(P, context.Context) (D, error)
	frameID func(D) string
	entry   View[P, D]
}

// Page infers a view's data type from the action. Pass the result to
// LoadViews and bind its Run method with Action.
func Page[C, D any, P controllerPointer[C]](name string, action func(P, context.Context) (D, error)) PageAction[P, D] {
	entry := View[P, D](view.HTMLName(name))
	binding := view.WithLayout(entry, ".", func(lookup func(string) error) (string, error) {
		return view.ControllerLayout[C, Controller](lookup, "", "")
	})
	return PageAction[P, D]{Page: binding, entry: entry, action: action}
}

// WithLayout requires a specific layout for this page, including on reload.
// Use a path from the template root without the .html.grail suffix.
func (p PageAction[P, D]) WithLayout(name string) PageAction[P, D] {
	p.Page = namedLayout(p.entry, name)
	return p
}

// WithoutLayout returns a copy that renders just the action template.
// Register the copy with LoadViews to skip layout discovery on every reload.
func (p PageAction[P, D]) WithoutLayout() PageAction[P, D] {
	p.Page = view.WithLayout(p.Page, ".", func(func(string) error) (string, error) { return "", nil })
	return p
}

// WantsFrame reports whether a single Turbo-Frame header matches id and
// stages Vary: Turbo-Frame even on a miss. Use it during an action to
// skip loading data outside the frame. Always authorize the content first.
func (c *Controller) WantsFrame(id string) bool {
	return wantsFrame(c, c.Request, id)
}

func wantsFrame(w HeaderWriter, r *http.Request, id string) bool {
	vary(w.Header(), "Turbo-Frame")
	frames := r.Header.Values("Turbo-Frame")
	return id != "" && len(frames) == 1 && frames[0] == id
}

// InFrame skips the layout when a single Turbo-Frame header matches the
// nonempty ID of the frame rendered by this page. The template supplies
// the frame element. All responses vary on Turbo-Frame.
func (p PageAction[P, D]) InFrame(id func(D) string) PageAction[P, D] {
	p.frameID = id
	return p
}

// Run calls the action and renders its successful result with status 200.
func (p PageAction[P, D]) Run(c P, ctx context.Context) (Response, error) {
	data, err := p.action(c, ctx)
	if err != nil {
		return nil, err
	}
	return p.Render(c, data, http.StatusOK), nil
}

// Render applies the page's layout and frame rules without running the action.
// Use it to redisplay a submitted form with a validation error.
func (p PageAction[P, D]) Render(c P, data D, status int) Response {
	if p.frameID == nil {
		return RenderView(c, p.entry, data, status)
	}
	id := p.frameID(data)
	return renderHTML(c, string(p.entry), data, status, &id)
}

// Renderer binds a standalone HTML view to one template revision for a job
// or transactional broadcast. Pass the current controller or a snapshot.
// Only the snapshot is retained. The helper must be an empty struct so the
// callback cannot capture request fields. Each call owns its output and
// discards partial bytes on error.
func Renderer[H ~struct{}, D any](from PinnedViews, entry View[H, D]) func(D) ([]byte, error) {
	snapshot := view.Resolve(from)
	return func(data D) ([]byte, error) {
		var b bytes.Buffer
		if err := entry.Execute(&b, snapshot, H{}, data); err != nil {
			return nil, err
		}
		return b.Bytes(), nil
	}
}

// RenderTurboView stages a standalone Turbo Stream template using the
// request's pinned views. As with Renderer, the helper must be stateless.
func RenderTurboView[H ~struct{}, D any](c controller, entry View[H, D], data D, status int) Response {
	snapshot := c.ViewSnapshot()
	return func(w http.ResponseWriter) error {
		turboHeader(w, status)
		return entry.Execute(w, snapshot, H{}, data)
	}
}

// RenderTurboStream returns already rendered Turbo Stream HTML, for example
// the same bytes published in a transaction. Only pass trusted markup.
func RenderTurboStream(body []byte, status int) Response {
	return func(w http.ResponseWriter) error {
		turboHeader(w, status)
		_, err := w.Write(body)
		return err
	}
}

func turboHeader(w http.ResponseWriter, status int) {
	w.Header().Del("Content-Length")
	w.Header().Set("Content-Type", TurboStream+"; charset=utf-8")
	w.WriteHeader(status)
}

// RenderView responds with a registered HTML entry. The entry fixes the
// controller and data types even when the action can also redirect.
func RenderView[C controller, D any](c C, entry View[C, D], data D, status int) Response {
	return renderHTML(c, string(entry), data, status, nil)
}

// RenderPrivate renders an authorized HTML view and checks the request
// against the resulting bytes. Clients must revalidate before reuse.
func RenderPrivate[C controller, D any](c C, entry View[C, D], data D) Response {
	snapshot, request := c.ViewSnapshot(), c.currentRequest()
	return func(w http.ResponseWriter) error {
		var body bytes.Buffer
		if err := entry.Execute(&body, snapshot, c, data); err != nil {
			return err
		}
		ServePrivate(w, request, "text/html; charset=utf-8", body.Bytes())
		return nil
	}
}

// Render selects an already declared page without invoking its action.
// A wrong target, controller or data type fails before Send commits.
func Render(c controller, name string, data any, status int) Response {
	return renderHTML(c, view.HTMLName(name), data, status, nil)
}

func renderHTML(c controller, path string, data any, status int, frameID *string) Response {
	snapshot := c.ViewSnapshot()
	return func(w http.ResponseWriter) error {
		if snapshot == nil {
			return errors.New("web: no views for this request")
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if frameID != nil && wantsFrame(w, c.currentRequest(), *frameID) {
			w.WriteHeader(status)
			return view.ExecuteBody(snapshot, w, path, c, data)
		}
		w.WriteHeader(status)
		return snapshot.Execute(w, path, c, data)
	}
}

// ViewContent holds the title and named sections for one page render.
// Embed it on a fresh receiver for each render.
type ViewContent = view.Content

// WithLayout binds a standalone HTML view to a required layout. Pass a
// logical path from the template root, without the .html.grail suffix.
// Register the binding in LoadViews and render through the original entry.
func WithLayout[C, D any](entry View[C, D], name string) ViewBinding {
	return namedLayout(entry, name)
}

func namedLayout[C, D any](entry View[C, D], name string) view.Page {
	return view.WithLayout(entry, ".", func(lookup func(string) error) (string, error) {
		if name == "." || !fs.ValidPath(name) {
			return "", errors.New("web: invalid layout path " + name)
		}
		return name, lookup(name)
	})
}

// Fragment caches an HTML entry rendered with a stateless helper.
// Revision identifies the application and its helper behavior. The caller
// key must distinguish all inputs, including any differences in visibility.
type Fragment[C, D any] = view.Fragment[C, D]

// FragmentStore holds trusted HTML in a dedicated cache key space.
type FragmentStore = view.Store
