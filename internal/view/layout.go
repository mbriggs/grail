package view

import "path"

// Resolve the wrapper alongside its page on every reload. Candidate names
// are logical paths. A failed read must reach the selection policy.
type Page struct {
	Binding
	root       string
	selectName func(func(string) error) (string, error)
}

func WithLayout(entry Binding, root string, selectName func(func(string) error) (string, error)) Page {
	return Page{entry, root, selectName}
}

func (p Page) layout(read func(string) (string, error)) (string, error) {
	file := func(name string) string { return path.Join(p.root, name+suffix(p.key().plain)) }
	name, err := p.selectName(func(candidate string) error {
		_, err := read(file(candidate))
		return err
	})
	if err != nil || name == "" {
		return "", err
	}
	return file(name), nil
}

// HTMLName resolves a logical name without cleaning it. Invalid filesystem
// paths must fail validation instead of aliasing a different entry.
func HTMLName(name string) string { return name + htmlSuffix }
