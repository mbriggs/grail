package view

import "path"

// Resolve the wrapper alongside its page on every reload. Candidate names
// are logical paths. A failed read must reach the selection policy.
type page struct {
	Binding
	root       string
	selectName func(func(string) error) (string, error)
}

func WithLayout(entry Binding, root string, selectName func(func(string) error) (string, error)) Binding {
	return page{entry, root, selectName}
}

func (p page) layout(read func(string) (string, error)) (string, error) {
	file := func(name string) string { return path.Join(p.root, name+htmlSuffix) }
	name, err := p.selectName(func(candidate string) error {
		_, err := read(file(candidate))
		return err
	})
	if err != nil || name == "" {
		return "", err
	}
	return file(name), nil
}
