package view

import (
	"fmt"
	"html/template"
	"io/fs"
	"reflect"
	"sync"
	"sync/atomic"
)

// Entry declares one way Go can enter a template. The same file can be
// validated for several controllers, or for a standalone helper receiver.
type Entry[C, D any] string

type key struct {
	name           string
	receiver, data reflect.Type
}

func (e Entry[C, D]) key() key {
	return key{string(e), reflect.TypeFor[C](), reflect.TypeFor[D]()}
}

type Binding interface{ key() key }

// Set only publishes complete snapshots. Pin one snapshot per render tree.
type Set struct {
	entries []key
	mu      sync.Mutex
	current atomic.Pointer[Snapshot]
}

type Snapshot struct{ templates map[key]*Template }

func Load(files fs.FS, entries ...Binding) (*Set, error) {
	s := new(Set)
	for _, entry := range entries {
		k := entry.key()
		if k.receiver.Kind() == reflect.Interface || k.data.Kind() == reflect.Interface {
			return nil, fmt.Errorf("%s: views require concrete receiver and data types", k.name)
		}
		s.entries = append(s.entries, k)
	}
	if err := s.Reload(files); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Set) Snapshot() *Snapshot { return s.current.Load() }

func (s *Set) Reload(files fs.FS) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := &Snapshot{templates: make(map[key]*Template, len(s.entries))}
	sources := make(map[string]string)
	read := func(name string) (string, error) {
		if src, ok := sources[name]; ok {
			return src, nil
		}
		b, err := fs.ReadFile(files, name)
		if err != nil {
			return "", err
		}
		sources[name] = string(b)
		return sources[name], nil
	}
	for _, k := range s.entries {
		if next.templates[k] != nil {
			continue
		}
		src, err := read(k.name)
		if err != nil {
			return err
		}
		c := compiler{name: k.name, src: src, read: read}
		t, err := c.compile(k.data, k.receiver)
		if err != nil {
			return fmt.Errorf("%w (view %v, data %v)", err, k.receiver, k.data)
		}
		next.templates[k] = t
	}
	s.current.Store(next)
	return nil
}

func (e Entry[C, D]) Render(s *Snapshot, c C, data D) (template.HTML, error) {
	k := e.key()
	t := s.templates[k]
	if t == nil {
		return "", fmt.Errorf("unregistered view %s (view %v, data %v)", k.name, k.receiver, k.data)
	}
	return t.Render(data, c)
}
