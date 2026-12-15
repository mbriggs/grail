package view

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash"
	"html/template"
	"reflect"
	"sync"
	"time"
)

// Fragment registers a standalone template. Revision names the application
// and helper contract. Change it when Go code changes the output.
type Fragment[C, D any] struct {
	Entry[C, D]
	Revision string
}

func (f Fragment[C, D]) revision() string { return f.Revision }

// Store holds trusted, immutable rendered HTML. Its key space must be
// reserved for fragments or otherwise disjoint from unrelated values.
type Store interface {
	Get(string) (template.HTML, bool)
	Set(string, template.HTML, time.Duration) bool
}

// Cached supplies the zero helper on misses. The caller's key must cover
// every input that affects output. The template tree has its own digest.
func (f Fragment[C, D]) Cached(s *Snapshot, store Store, key string, data D) (template.HTML, error) {
	t := s.templates[f.key()]
	if t.digest == "" || t.revision != f.Revision {
		return "", fmt.Errorf("unregistered shared fragment %s", f.Entry)
	}
	key = t.digest + key
	if html, ok := store.Get(key); ok {
		return html, nil
	}
	var helper C
	html, err := t.body.Render(data, helper)
	if err == nil {
		store.Set(key, html, 0)
	}
	return html, err
}

// Type.String can shorten different import paths to the same package name.
// Assign one process-local namespace per registered type pair, shared across
// reloads and independent sets. Never retain a template or request here.
var fragmentTypes sync.Map // [2]reflect.Type -> string

// Frame names and sources separately. The compiler visits every literal
// partial in source order, including those in untaken branches.
func digestField(h hash.Hash, field string) {
	var size [8]byte
	binary.BigEndian.PutUint64(size[:], uint64(len(field)))
	h.Write(size[:])
	h.Write([]byte(field))
}

func (t *renderTree) dependencies(k key, revision string, read func(string) (string, error)) func(string) (string, error) {
	h := sha256.New()
	digestField(h, revision)
	namespace, _ := fragmentTypes.LoadOrStore([2]reflect.Type{k.receiver, k.data}, rand.Text())
	digestField(h, namespace.(string))
	t.revision = revision
	return func(name string) (string, error) {
		src, err := read(name)
		digestField(h, name)
		digestField(h, src)
		t.digest = string(h.Sum(nil))
		return src, err
	}
}
