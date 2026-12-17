package view

import (
	"bytes"
	"fmt"
	"html/template"
	"io"
	"io/fs"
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
	name           string
	receiver, data reflect.Type
	plain          bool
}

func (e Entry[C, D]) key() key {
	return key{string(e), reflect.TypeFor[C](), reflect.TypeFor[D](), false}
}

// Text has a distinct key so HTML callers cannot retrieve unescaped text.
type Text[C, D any] string

func (e Text[C, D]) key() key {
	return key{string(e), reflect.TypeFor[C](), reflect.TypeFor[D](), true}
}

func (e Text[C, D]) Render(s *Snapshot, c C, data D) (string, error) {
	var b strings.Builder
	if err := s.execute(&b, e.key(), c, data, true); err != nil {
		return "", err
	}
	return b.String(), nil
}

type Binding interface{ binding() }

// Set only publishes complete snapshots. Pin one snapshot per render tree.
type Set struct {
	entries  []entryBinding
	handlers []Handler
	mu       sync.Mutex
	current  atomic.Pointer[Snapshot]
	watch    *watch
}

type Snapshot struct{ templates map[key]renderTree }
type renderTree struct {
	body, layout     executable
	revision, digest string
}

func Load(files fs.FS, entries ...Binding) (*Set, error) {
	return load(files, nil, entries)
}

func load(files fs.FS, dev *watch, entries []Binding) (*Set, error) {
	s := &Set{watch: dev}
	for _, binding := range entries {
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
		k := entry.key()
		if !fs.ValidPath(k.name) || !strings.HasSuffix(k.name, suffix(k.plain)) {
			return nil, fmt.Errorf("%q: expected a view path ending in %s", k.name, suffix(k.plain))
		}
		if k.receiver.Kind() == reflect.Interface || k.data.Kind() == reflect.Interface {
			return nil, fmt.Errorf("%s: views require concrete receiver and data types", k.name)
		}
		s.entries = append(s.entries, entry)
	}
	if err := s.Reload(files); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Set) Snapshot() *Snapshot {
	if s.watch != nil {
		if err := s.refresh(); err != nil {
			s.watch.report(err)
		}
	}
	return s.current.Load()
}

type source struct {
	text string
	err  error
}

func (s *Set) Reload(files fs.FS) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sources := make(map[string]source)
	if err := s.compile(files, sources); err != nil {
		return err
	}
	if s.watch != nil {
		s.watch.files, s.watch.checked = files, sources
	}
	return nil
}

func (s *Set) compile(files fs.FS, sources map[string]source) error {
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
		if _, ok := next.templates[k]; ok {
			return fmt.Errorf("duplicate binding for %s (view %v, data %v)", k.name, k.receiver, k.data)
		}
		var tree renderTree
		sourceFor := read
		if f, ok := entry.(interface{ revision() string }); ok {
			if f.revision() == "" || k.receiver.Kind() != reflect.Struct || k.receiver.Size() != 0 {
				return fmt.Errorf("%s: shared fragments need a stateless helper and explicit revision", k.name)
			}
			var err error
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
		if p, ok := entry.(interface {
			layout(readView) (string, error)
		}); ok {
			name, err := p.layout(read)
			if err != nil {
				return err
			}
			if name != "" {
				typ := htmlType
				if k.plain {
					typ = reflect.TypeFor[string]()
				}
				tree.layout, err = compile(key{name, k.receiver, typ, k.plain}, read)
				if err != nil {
					return err
				}
			}
		}
		next.templates[k] = tree
	}
	s.current.Store(next)
	return nil
}

func (e Entry[C, D]) Render(s *Snapshot, c C, data D) (template.HTML, error) {
	var b strings.Builder
	if err := e.Execute(&b, s, c, data); err != nil {
		return "", err
	}
	return template.HTML(b.String()), nil
}

// Renderer binds a snapshot and helper for repeated rendering outside
// a request. Each call owns its output and discards partial bytes on error.
// The helper must be safe to reuse, including across concurrent calls.
func (e Entry[C, D]) Renderer(s *Snapshot, helper C) func(D) ([]byte, error) {
	return func(data D) ([]byte, error) {
		var b bytes.Buffer
		if err := e.Execute(&b, s, helper, data); err != nil {
			return nil, err
		}
		return b.Bytes(), nil
	}
}

// Execute writes to a caller-owned buffer. Discard it on error.
// Only the inner page must finish before the layout can read named content.
func (e Entry[C, D]) Execute(w io.Writer, s *Snapshot, c C, data D) error {
	return s.execute(w, e.key(), c, data, true)
}

// Execute resolves a dynamic render against a previously compiled binding.
// Include both types so a name alone can never select a different contract.
func (s *Snapshot) Execute(w io.Writer, name string, c, data any) error {
	return s.execute(w, key{name, reflect.TypeOf(c), reflect.TypeOf(data), false}, c, data, true)
}

// ExecuteBody renders the registered HTML template without its layout.
func ExecuteBody(s *Snapshot, w io.Writer, name string, c, data any) error {
	return s.execute(w, key{name, reflect.TypeOf(c), reflect.TypeOf(data), false}, c, data, false)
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
	var body strings.Builder
	err := t.body.Execute(&body, f)
	if err != nil {
		return err
	}
	if k.plain {
		f.Data = body.String()
	} else {
		f.Data = template.HTML(body.String())
	}
	return t.layout.Execute(w, f)
}
