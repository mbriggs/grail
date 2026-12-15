package dispatch

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"reflect"
	"strings"

	"grail/internal/naming"
	"grail/internal/view"
)

const NoLayout = "-"

type controller interface{ setRequest(*http.Request) }
type controllerPointer[C any] interface {
	*C
	controller
}

// Empty choices inherit. A named choice must exist. Only a missing
// conventional layout allows us to try the next controller.
func layout[C any, P controllerPointer[C]](lookup func(string) error, defaultName, override string) (string, error) {
	if err := checkController[C](); err != nil {
		return "", err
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
	for t := reflect.TypeFor[P](); t != nil && t.Elem() != reflect.TypeFor[Controller](); {
		parent, err := parentController(t)
		if err != nil {
			return "", err
		}
		name := naming.Snake(strings.TrimSuffix(t.Elem().Name(), "Controller"))
		if name == "application" {
			break
		}
		if name != "" {
			candidate := "layouts/" + name
			if err := lookup(candidate); !errors.Is(err, fs.ErrNotExist) {
				return candidate, err
			}
		}
		t = parent
	}
	if err := lookup("layouts/application"); !errors.Is(err, fs.ErrNotExist) {
		return "layouts/application", err
	}
	return "", nil
}

func parentController(t reflect.Type) (reflect.Type, error) {
	var parent reflect.Type
	for field := range t.Elem().Fields() {
		if !field.Anonymous {
			continue
		}
		base := field.Type
		if base.Kind() != reflect.Pointer {
			base = reflect.PointerTo(base)
		}
		if !base.Implements(reflect.TypeFor[controller]()) {
			continue
		}
		if parent != nil {
			return nil, fmt.Errorf("%v embeds multiple controllers %v and %v", t, parent, base)
		}
		parent = base
	}
	return parent, nil
}

// HTML adds layout selection to a page binding. Fragments use a plain entry.
func HTML[C, D any, P controllerPointer[C]](page Page[C, D], root, defaultName, override string) view.Binding {
	return view.WithLayout(page, root, func(lookup func(string) error) (string, error) {
		return layout[C, P](lookup, defaultName, override)
	})
}
