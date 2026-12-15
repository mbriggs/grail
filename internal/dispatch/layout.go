package dispatch

import (
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"strings"

	"grail/internal/naming"
	"grail/internal/view"
	"grail/web"
)

const NoLayout = "-"

// Empty choices inherit. A named choice must exist. Only a missing
// conventional layout allows us to try the next controller.
func layout[C any](lookup func(string) error, defaultName, override string) (string, error) {
	chain, err := controllers(reflect.TypeFor[C]())
	if err != nil {
		return "", err
	}
	if chain == nil {
		return "", fmt.Errorf("%v must embed web.Controller by value", reflect.TypeFor[C]())
	}
	if override == "" {
		override = defaultName
	}
	if override == NoLayout {
		return "", nil
	}
	if override != "" {
		name := "layouts/" + override
		return name, lookup(name)
	}
	for _, t := range chain {
		name := naming.Snake(strings.TrimSuffix(t.Name(), "Controller"))
		if name == "application" {
			break
		}
		if name != "" {
			candidate := "layouts/" + name
			if err := lookup(candidate); !errors.Is(err, fs.ErrNotExist) {
				return candidate, err
			}
		}
	}
	if err := lookup("layouts/application"); !errors.Is(err, fs.ErrNotExist) {
		return "layouts/application", err
	}
	return "", nil
}

// Layout inheritance follows only value embeddings that lead to web.Controller.
// Ignore anonymous helper types and never follow a pointer into shared state.
func controllers(t reflect.Type) ([]reflect.Type, error) {
	if t == reflect.TypeFor[web.Controller]() {
		return []reflect.Type{}, nil
	}
	var chain []reflect.Type
	if t.Kind() == reflect.Struct {
		for field := range t.Fields() {
			if !field.Anonymous || field.Type.Kind() != reflect.Struct {
				continue
			}
			parents, err := controllers(field.Type)
			if err != nil {
				return nil, err
			}
			if parents == nil {
				continue
			}
			if chain != nil {
				return nil, fmt.Errorf("%v embeds multiple controllers", t)
			}
			chain = append([]reflect.Type{t}, parents...)
		}
	}
	return chain, nil
}

// HTML adds layout selection to a page binding. Fragments use a plain entry.
func HTML[C, D any](page Page[C, D], root, defaultName, override string) view.Binding {
	return view.WithLayout(page, root, func(lookup func(string) error) (string, error) {
		return layout[C](lookup, defaultName, override)
	})
}
