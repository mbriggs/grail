package web

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"reflect"

	"github.com/mbriggs/grail/internal/view"
)

// View is a typed entry for a standalone render or a helper called from Go.
// Use a logical name such as products/_card or its full .html.grail path.
type View[C, D any] = view.Entry[C, D]

// TurboStreamView is a typed entry whose template changes parts of the current page.
// Register it with LoadViews, and answer with its Render method when WantsTurboStream
// is true.
type TurboStreamView[C view.Pinned, D any] = view.TurboStream[C, D]
type ViewSet = view.Set
type ViewSnapshot = view.Snapshot

// PinnedViews is a request controller or an explicit view snapshot.
// Outside a request, take one snapshot for all renders in a job.
type PinnedViews = view.Pinned

type ViewBinding = view.Binding

// discoverLayouts gives each controller view the layout that Page would find.
// Entries registered with WithLayout or WithoutLayout keep their choice.
func discoverLayouts(entries []ViewBinding) []ViewBinding {
	bindings := make([]ViewBinding, len(entries))
	for i, entry := range entries {
		bindings[i] = view.DefaultLayout(entry, func(receiver reflect.Type) view.SelectLayout {
			if receiver.Kind() != reflect.Pointer || !receiver.Implements(reflect.TypeFor[controller]()) {
				return nil
			}
			return func(lookup func(string) error) (string, error) {
				return layoutFor(receiver.Elem(), lookup)
			}
		})
	}
	return bindings
}

// MustLoadApplicationViews loads the embedded views directory and panics on
// startup errors. A nonempty devDir selects live templates from that directory.
// Rejected edits are logged. Controllers return 503 until compilation succeeds.
// Views of an embed.FS are compiled once and reused by every site in the process.
func MustLoadApplicationViews(files fs.FS, devDir string, entries ...ViewBinding) *ViewSet {
	var views *ViewSet
	var err error
	if devDir != "" {
		views, err = view.WatchApplication(os.DirFS(devDir), func(err error) {
			slog.Error("view reload: template rejected", "error", err)
		}, discoverLayouts(entries)...)
	} else {
		views, err = loadApplicationViews(files, entries)
	}
	if err != nil {
		panic(err)
	}
	return views
}

func loadApplicationViews(files fs.FS, entries []ViewBinding) (*ViewSet, error) {
	if fixed, ok := files.(embed.FS); ok {
		return view.LoadEmbedded(fixed, "views", discoverLayouts(entries)...)
	}
	files, err := fs.Sub(files, "views")
	if err != nil {
		return nil, err
	}
	return LoadViews(files, entries...)
}

// LoadViews validates every entry, its literal partials and its layout.
// A View with a controller receiver finds its layout as Page does. Register a
// frame or other fragment with WithoutLayout. A helper view has no layout
// unless WithLayout names one.
// Set Controller.Views on the prototype before registering handlers.
func LoadViews(files fs.FS, entries ...ViewBinding) (*ViewSet, error) {
	return view.Load(files, discoverLayouts(entries)...)
}

// ViewSnapshot returns the revision pinned before the action started.
// Pass the controller directly to Renderer, standalone entries and fragments.
func (c *Controller) ViewSnapshot() *ViewSnapshot { return c.snapshot }

type pageBinding = view.Page

// PageAction binds an action to its validated HTML page.
type PageAction[P controller, D any] struct {
	pageBinding
	action  func(P, context.Context) (D, error)
	frameID func(D) string
	entry   View[P, D]
}

// Page infers a view's data type from the action. Pass the result to
// LoadViews and bind its Run method with BindActions.
func Page[C, D any, P controllerPointer[C]](name string, action func(P, context.Context) (D, error)) PageAction[P, D] {
	entry := View[P, D](view.HTMLName(name))
	binding := view.WithLayout(entry, ".", controllerLayout[C])
	return PageAction[P, D]{pageBinding: binding, entry: entry, action: action}
}

// WithLayout requires a specific layout for this page, including on reload.
// Use a name under layouts/ or a path from the template root without .html.grail.
func (p PageAction[P, D]) WithLayout(name string) PageAction[P, D] {
	p.pageBinding = view.NamedLayout(p.entry, name)
	return p
}

// WithoutLayout returns a copy that renders just the action template.
// Register the copy with LoadViews to skip layout discovery on every reload.
func (p PageAction[P, D]) WithoutLayout() PageAction[P, D] {
	p.pageBinding = view.NoLayout(p.entry)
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
	return p.Again(c, ctx, http.StatusOK)
}

// Again runs the page's action and renders it with another status, such as 422 for a form
// that wasn't saved. Keep what was sent in a field of the controller, and let the action
// show it. The action loads everything else anew, including the {id} of WithID.
//
// Before filters don't run again. If access can change during the request, check it in the
// action.
func (p PageAction[P, D]) Again(c P, ctx context.Context, status int) (Response, error) {
	forgetReturn(c.currentRequest())
	data, err := p.action(c, ctx)
	noteReturn(c.currentRequest(), err, p.action)
	if err != nil {
		return nil, err
	}
	return p.Render(c, data, status), nil
}

// Render applies the page's layout and frame rules to data that you already have.
// Again runs the page's action for it.
func (p PageAction[P, D]) Render(c P, data D, status int) Response {
	return renderHTML(c, p.entry, data, status, p.frameID)
}

// Renderer binds a standalone HTML view to one template revision for a job
// or transactional broadcast. Pass the current controller or a snapshot.
// Only the snapshot is retained. The helper must have no fields, so the callback
// cannot capture a request. An application helper that embeds helper.Base
// qualifies. Each call owns its output and discards partial bytes on error.
func Renderer[H, D any](from PinnedViews, entry View[H, D]) func(D) ([]byte, error) {
	snapshot := view.Resolve(from)
	return func(data D) ([]byte, error) {
		var b bytes.Buffer
		if err := view.ExecuteShared(&b, snapshot, entry, data); err != nil {
			return nil, err
		}
		return b.Bytes(), nil
	}
}

// RenderTurboStream returns already rendered Turbo Stream HTML, for example
// the same bytes published in a transaction. Only pass trusted markup. To answer
// from a template, declare a TurboStreamView.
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

// Render responds with a registered HTML entry. The entry fixes the
// controller and data types even when the action can also redirect.
// It adds the controller's layout unless the entry was registered with
// another, or with WithoutLayout.
func Render[C controller, D any](c C, entry View[C, D], data D, status int) Response {
	return renderHTML(c, entry, data, status, nil)
}

// RenderPrivate renders an authorized HTML view with a content-derived ETag.
// The client may retain the response but must revalidate it before reuse.
func RenderPrivate[C controller, D any](c C, entry View[C, D], data D) Response {
	snapshot := c.ViewSnapshot()
	return func(w http.ResponseWriter) error {
		var body bytes.Buffer
		if err := view.ExecuteHTML(snapshot, &body, entry, c, data, true); err != nil {
			return err
		}
		ServePrivate(w, c.currentRequest(), "text/html; charset=utf-8", body.Bytes())
		return nil
	}
}

func renderHTML[C controller, D any](c C, entry View[C, D], data D, status int, frameID func(D) string) Response {
	var id string
	if frameID != nil {
		id = frameID(data)
	}
	snapshot := c.ViewSnapshot()
	return func(w http.ResponseWriter) error {
		if snapshot == nil {
			return errors.New("web: no views for this request")
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		layout := frameID == nil || !wantsFrame(w, c.currentRequest(), id)
		w.WriteHeader(status)
		return view.ExecuteHTML(snapshot, w, entry, c, data, layout)
	}
}

// ViewContent holds the title and named sections for one page render.
// Embed it on a fresh receiver for each render.
type ViewContent = view.Content

// Fragment caches an HTML entry rendered with a stateless helper.
// Revision identifies the application and its helper behavior. The caller
// key must distinguish all inputs, including any differences in visibility.
type Fragment[C, D any] = view.Fragment[C, D]
