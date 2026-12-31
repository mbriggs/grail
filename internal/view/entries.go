package view

import (
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"net/http"
	"path"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
)

// Entry keys use the native suffix. Resolution always preserves the format.
const htmlSuffix = ".html.grail"
const textSuffix = ".text.grail"

func suffix(plain bool) string {
	if plain {
		return textSuffix
	}
	return htmlSuffix
}

// Entry declares one way Go can enter a template. The same file can be
// validated for several controllers, or for a standalone helper receiver.
type Entry[C, D any] string

type key struct {
	receiver, data reflect.Type
	name           string
	plain          bool
}

// A supplied extension must identify an HTML entry. Never reinterpret an
// explicit text format or another handler as an extensionless name.
func (e Entry[C, D]) filename() string {
	name := string(e)
	if path.Ext(name) != "" {
		return name
	}
	return HTMLName(name)
}

func (e Entry[C, D]) key() key {
	return key{name: e.filename(), receiver: reflect.TypeFor[C](), data: reflect.TypeFor[D](), plain: false}
}

// TurboStreamType is the media type of an answer that changes parts of a page.
const TurboStreamType = "text/vnd.turbo-stream.html"

// TurboStream is an entry whose content is Turbo Streams. It never has a layout.
type TurboStream[C Pinned, D any] string

func (e TurboStream[C, D]) key() key { return Entry[C, D](e).key() }

// Render answers with the changes in the template. Refuse a change with status 422,
// since Turbo applies the streams for that status too. No cache may store the answer
// unless the action set its own Cache-Control.
func (e TurboStream[C, D]) Render(c C, data D, status int) func(http.ResponseWriter) error {
	snapshot := c.ViewSnapshot()
	return func(w http.ResponseWriter) error {
		h := w.Header()
		h.Del("Content-Length")
		h.Set("Content-Type", TurboStreamType+"; charset=utf-8")
		if h.Get("Cache-Control") == "" {
			h.Set("Cache-Control", "private, no-store")
		}
		w.WriteHeader(status)
		return ExecuteHTML(snapshot, w, Entry[C, D](e), c, data, false)
	}
}

// Text has a distinct key so HTML callers cannot retrieve unescaped text.
type Text[C, D any] string

func (e Text[C, D]) key() key {
	return key{name: string(e), receiver: reflect.TypeFor[C](), data: reflect.TypeFor[D](), plain: true}
}

func (e Text[C, D]) Render(s Pinned, c C, data D) (string, error) {
	var b strings.Builder
	if err := Resolve(s).execute(&b, e.key(), c, data, true); err != nil {
		return "", err
	}
	return b.String(), nil
}

type Binding interface{ binding() }

// Set only publishes complete snapshots. Pin one snapshot per render tree.
type Set struct {
	current  atomic.Pointer[Snapshot]
	watch    *watch
	entries  []entryBinding
	handlers []Handler
	mu       sync.Mutex
}

type Snapshot struct{ templates map[key]renderTree }

// Pinned supplies a single revision. A reloadable Set cannot be used here.
type Pinned interface{ ViewSnapshot() *Snapshot }

func (s *Snapshot) ViewSnapshot() *Snapshot { return s }

func Resolve(p Pinned) *Snapshot {
	if p == nil {
		return nil
	}
	return p.ViewSnapshot()
}

type renderTree struct {
	body, layout     executable
	revision, digest string
}

func Load(files fs.FS, entries ...Binding) (*Set, error) {
	return load(files, nil, nil, entries)
}

func load(files fs.FS, dev *watch, from *embedded, entries []Binding) (*Set, error) {
	if dev != nil && dev.report == nil {
		return nil, fmt.Errorf("view: development reload needs an error reporter")
	}
	s := &Set{watch: dev}
	seen := make(map[key]bool, len(entries))
	for _, binding := range entries {
		if v := reflect.ValueOf(binding); v.Kind() == reflect.Pointer && v.IsNil() {
			return nil, fmt.Errorf("nil view binding %T", binding)
		}
		if h, ok := binding.(Handler); ok {
			if err := s.register(h); err != nil {
				return nil, err
			}
			continue
		}
		entry, ok := binding.(entryBinding)
		if !ok {
			return nil, fmt.Errorf("invalid view binding %T", binding)
		}
		if err := validateEntry(entry, seen); err != nil {
			return nil, err
		}
		s.entries = append(s.entries, entry)
	}
	if len(s.handlers) > 0 {
		from = nil // Two handlers can't be compared.
	}
	if err := s.publish(files, from); err != nil {
		if dev == nil || !dev.recoverStartup || len(dev.checked) == 0 {
			return nil, err
		}
		dev.report(err)
	}
	return s, nil
}

// Reject invalid declarations before reading any files. A source edit can
// repair the first template compilation, but cannot change these bindings.
func validateEntry(entry entryBinding, seen map[key]bool) error {
	k := entry.key()
	if !fs.ValidPath(k.name) || !strings.HasSuffix(k.name, suffix(k.plain)) {
		return fmt.Errorf("%q: expected a view path ending in %s", k.name, suffix(k.plain))
	}
	if k.receiver.Kind() == reflect.Interface || k.data.Kind() == reflect.Interface {
		return fmt.Errorf("%s: views require concrete receiver and data types", k.name)
	}
	if seen[k] {
		return fmt.Errorf("duplicate binding for %s (view %v, data %v)", k.name, k.receiver, k.data)
	}
	seen[k] = true
	if f, ok := entry.(interface{ revision() string }); ok && (f.revision() == "" || k.receiver.Kind() != reflect.Struct || k.receiver.Size() != 0) {
		return fmt.Errorf("%s: shared fragments need a stateless helper and explicit revision", k.name)
	}
	return nil
}

func (s *Set) Snapshot() *Snapshot {
	snapshot, _ := s.Latest()
	return snapshot
}

// Latest also returns the error from the last edit until it is repaired.
// The snapshot is then the previous version, or nil if none has compiled.
func (s *Set) Latest() (*Snapshot, error) {
	if s.watch == nil {
		return s.current.Load(), nil
	}
	if err := s.refresh(); err != nil {
		s.watch.report(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current.Load(), s.watch.rejected
}

type source struct {
	err  error
	text string
}

func (s *Set) Reload(files fs.FS) error { return s.publish(files, nil) }

func (s *Set) publish(files fs.FS, from *embedded) error {
	if files == nil {
		return fmt.Errorf("view: missing filesystem")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sources := make(map[string]source)
	err := s.compile(files, sources, from)
	if s.watch != nil && (err == nil || s.current.Load() == nil) {
		s.watch.files, s.watch.checked, s.watch.rejected = files, sources, err
	}
	return err
}

func (s *Set) compile(files fs.FS, sources map[string]source, from *embedded) error {
	next := &Snapshot{templates: make(map[key]renderTree, len(s.entries))}
	read := s.reader(files, sources)
	compile := func(k key, read readView) (executable, error) {
		name, src, err := read(k.name)
		if err != nil {
			return nil, err
		}
		c := compiler{name: name, src: src, read: read}
		if k.plain {
			return c.compileText(k.data, k.receiver)
		}
		t, err := c.compile(k.data, k.receiver)
		if err != nil {
			return nil, fmt.Errorf("%w (view %v, data %v)", err, k.receiver, k.data)
		}
		return t.html, nil
	}
	for _, entry := range s.entries {
		k := entry.key()
		layout, err := layoutOf(entry, read)
		if err != nil {
			return err
		}
		id := from.id(entry, layout)
		if tree, ok := from.find(id); ok {
			next.templates[k] = tree
			continue
		}
		var tree renderTree
		sourceFor := read
		if f, ok := entry.(interface{ revision() string }); ok {
			sourceFor, err = tree.dependencies(k, f.revision(), read)
			if err != nil {
				return err
			}
		}
		body, err := compile(k, sourceFor)
		if err != nil {
			return err
		}
		tree.body = body
		if layout != "" {
			typ := htmlType
			if k.plain {
				typ = reflect.TypeFor[string]()
			}
			tree.layout, err = compile(key{name: layout, receiver: k.receiver, data: typ, plain: k.plain}, read)
			if err != nil {
				return err
			}
		}
		next.templates[k] = from.keep(id, tree)
	}
	s.current.Store(next)
	return nil
}

// layoutOf returns the layout's file, or "" for an entry that renders alone.
func layoutOf(entry entryBinding, read readView) (string, error) {
	p, ok := entry.(interface {
		layout(readView) (string, error)
	})
	if !ok {
		return "", nil
	}
	return p.layout(read)
}

func (e Entry[C, D]) Render(s Pinned, c C, data D) (template.HTML, error) {
	var b renderedBuffer
	if err := e.Execute(&b, s, c, data); err != nil {
		return "", err
	}
	return b.html(), nil
}

// Execute writes to a caller-owned buffer. Discard it on error.
// Only the inner page must finish before the layout can read named content.
func (e Entry[C, D]) Execute(w io.Writer, s Pinned, c C, data D) error {
	return Resolve(s).execute(w, e.key(), c, data, true)
}

// ExecuteShared renders HTML that many visitors receive. Its helper must have
// no fields, so it cannot hold one visitor's request.
func ExecuteShared[H, D any](w io.Writer, s Pinned, entry Entry[H, D], data D) error {
	if t := reflect.TypeFor[H](); t.Kind() != reflect.Struct || t.Size() != 0 {
		return fmt.Errorf("web: %v holds data, so shared HTML cannot use it", t)
	}
	var helpers H
	return entry.Execute(w, s, helpers, data)
}

// ExecuteHTML checks both concrete types against the registered entry,
// including when a controller passes an interface value.
func ExecuteHTML[C, D any](s *Snapshot, w io.Writer, entry Entry[C, D], c C, data D, layout bool) error {
	k := key{name: entry.filename(), receiver: reflect.TypeOf(c), data: reflect.TypeOf(data)}
	return s.execute(w, k, c, data, layout)
}

func (s *Snapshot) execute(w io.Writer, k key, c, data any, layout bool) error {
	if s == nil {
		return fmt.Errorf("missing snapshot for view %s", k.name)
	}
	t, ok := s.templates[k]
	if !ok {
		return fmt.Errorf("unregistered view %s (view %v, data %v)", k.name, k.receiver, k.data)
	}
	f := frame{Data: data, View: c}
	if !layout || t.layout == nil {
		return t.body.Execute(w, f)
	}
	var body renderedBuffer
	err := t.body.Execute(&body, f)
	if err != nil {
		return err
	}
	if k.plain {
		f.Data = body.String()
	} else {
		f.Data = body.html()
	}
	return t.layout.Execute(w, f)
}
