package view

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"hash"
	"html/template"
	"reflect"
	"strings"
	"time"
)

// Fragment registers a standalone template. Revision names the application
// and helper/data contract. Change it when Go code changes the output.
// Use package-level types so every replica can identify the binding.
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

// Digest identifies the fragment's template tree, types and helper revision
// in this snapshot. Include it alongside the data in a response validator.
func (f Fragment[C, D]) Digest(s Pinned) (string, error) {
	t, err := f.tree(s)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString([]byte(t.digest)), nil
}

func (f Fragment[C, D]) tree(p Pinned) (renderTree, error) {
	s := Resolve(p)
	if s == nil {
		return renderTree{}, fmt.Errorf("missing snapshot for fragment %s", f.Entry)
	}
	t := s.templates[f.key()]
	if t.digest == "" || t.revision != f.Revision {
		return renderTree{}, fmt.Errorf("unregistered shared fragment %s", f.Entry)
	}
	return t, nil
}

// Cached supplies the zero helper on misses. The caller's key must cover
// every input that affects output. The template tree has its own digest.
func (f Fragment[C, D]) Cached(s Pinned, store Store, key string, data D) (template.HTML, error) {
	t, err := f.cacheTree(s, store)
	if err != nil {
		return "", err
	}
	return f.cached(t, store, key, data)
}

// Collection renders items in order, including duplicates. The key must
// cover every rendered value. Return an empty key to bypass the store
// for one item. An error discards the output of the whole collection.
func (f Fragment[C, D]) Collection(s Pinned, store Store, items []D, key func(D) string) (template.HTML, error) {
	t, err := f.cacheTree(s, store)
	if err != nil {
		return "", err
	}
	if key == nil {
		return "", fmt.Errorf("missing collection key for fragment %s", f.Entry)
	}
	// Join once the exact output size is known. Growing a buffer repeatedly
	// copies earlier cards even when the whole collection is cached.
	parts := make([]string, len(items))
	for i, item := range items {
		var body template.HTML
		if k := key(item); k != "" {
			body, err = f.cached(t, store, k, item)
		} else {
			var helper C
			body, err = capture(t.body, frame{Data: item, View: helper})
		}
		if err != nil {
			return "", err
		}
		parts[i] = string(body)
	}
	// #nosec G203 -- Every part is an already rendered template.HTML from capture or the trusted fragment store.
	return template.HTML(strings.Join(parts, "")), nil
}

func (f Fragment[C, D]) cacheTree(s Pinned, store Store) (renderTree, error) {
	t, err := f.tree(s)
	if err != nil {
		return renderTree{}, err
	}
	v := reflect.ValueOf(store)
	if store == nil || (v.Kind() == reflect.Pointer && v.IsNil()) {
		return renderTree{}, fmt.Errorf("missing store for fragment %s", f.Entry)
	}
	return t, nil
}

func (f Fragment[C, D]) cached(t renderTree, store Store, key string, data D) (template.HTML, error) {
	key = fragmentKey(t.digest, key)
	if html, ok := store.Get(key); ok {
		return html, nil
	}
	var helper C
	html, err := capture(t.body, frame{Data: data, View: helper})
	if err == nil {
		store.Set(key, html, 0)
	}
	return html, err
}

// The first part has fixed width. Keep a pair of SHA-256 digests on the
// stack for Campfire. Longer caller keys grow the buffer without truncation.
func fragmentKey(digest, key string) string {
	var pair [2 * sha256.Size]byte
	input := append(pair[:0], digest...)
	sum := sha256.Sum256(append(input, key...))
	return string(base64.RawURLEncoding.AppendEncode(pair[:0], sum[:]))
}

// A pointer has no package path and Type.String can abbreviate unrelated
// types identically. Use import paths and require a named wrapper when
// reflection cannot describe the defining package of every type argument.
func fragmentType(t reflect.Type) string {
	depth := 0
	for t.Kind() == reflect.Pointer && t.Name() == "" {
		depth++
		t = t.Elem()
	}
	if t.Name() == "" || strings.Contains(t.Name(), "[") {
		return ""
	}
	return strings.Repeat("*", depth) + t.PkgPath() + "." + t.Name()
}

// Frame names and sources separately. The compiler visits every literal
// partial in source order, including those in untaken branches.
func digestField(h hash.Hash, field string) {
	var size [8]byte
	binary.BigEndian.PutUint64(size[:], uint64(len(field)))
	h.Write(size[:])
	h.Write([]byte(field))
}

func (t *renderTree) dependencies(k key, revision string, read readView) (readView, error) {
	h := sha256.New()
	digestField(h, "grail/view/fragment/v1")
	digestField(h, revision)
	for _, typ := range []reflect.Type{k.receiver, k.data} {
		name := fragmentType(typ)
		if name == "" {
			return nil, fmt.Errorf("%s: shared fragment needs a named non-generic type for %v", k.name, typ)
		}
		digestField(h, name)
	}
	t.revision = revision
	return func(name string) (string, string, error) {
		name, src, err := read(name)
		digestField(h, name)
		digestField(h, src)
		t.digest = string(h.Sum(nil))
		return name, src, err
	}, nil
}
