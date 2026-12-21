package view

import (
	"errors"
	"io/fs"
	"path"
	"strings"
)

// Page resolves its layout on every reload. Candidate names are logical
// paths. Read failures reach the selection policy.
type Page struct {
	entryBinding
	selectName func(func(string) error) (string, error)
	root       string
}

func WithLayout(entry entryBinding, root string, selectName func(func(string) error) (string, error)) Page {
	return Page{entryBinding: entry, root: root, selectName: selectName}
}

func (p Page) key() key {
	if p.entryBinding == nil || p.selectName == nil {
		return key{}
	}
	return p.entryBinding.key()
}

func (p Page) layout(read readView) (string, error) {
	file := func(name string) string { return path.Join(p.root, name+suffix(p.key().plain)) }
	name, err := p.selectName(func(candidate string) error {
		_, _, err := read(file(candidate))
		return err
	})
	if err != nil || name == "" {
		return "", err
	}
	return file(name), nil
}

// HTMLName resolves a logical name without cleaning it. Invalid filesystem
// paths must fail validation instead of aliasing a different entry.
func HTMLName(name string) string {
	if strings.HasSuffix(name, htmlSuffix) || name == "." || !fs.ValidPath(name) {
		return name
	}
	return name + htmlSuffix
}

// WithLayout binds a standalone HTML entry to a required layout. Register
// the result with the view set and render through the original entry.
// A simple name resolves under layouts/. Paths start at the template root.
func (e Entry[C, D]) WithLayout(name string) Binding {
	return NamedLayout(e, name)
}

// NamedLayout shares explicit layout selection with controller pages.
func NamedLayout(entry entryBinding, name string) Page {
	return WithLayout(entry, ".", func(lookup func(string) error) (string, error) {
		if name == "." || !fs.ValidPath(name) {
			return "", errors.New("invalid layout path " + name)
		}
		candidate := name
		if !strings.Contains(name, "/") {
			candidate = "layouts/" + name
		}
		return candidate, lookup(candidate)
	})
}
