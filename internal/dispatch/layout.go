package dispatch

import (
	"fmt"
	"net/http"
	"reflect"
	"strings"

	"grail/internal/naming"
)

const NoLayout = "-"

type controller interface{ setRequest(*http.Request) }
type controllerPointer[C any] interface {
	*C
	controller
}

// Layout resolves against one template snapshot at registration or reload.
// Empty choices inherit. A named choice must exist. No match by convention
// leaves the page unwrapped. Fragments bypass layout lookup entirely.
func Layout[C any, T any, P controllerPointer[C]](lookup func(string) *T, defaultName, override string) (*T, error) {
	if override == "" {
		override = defaultName
	}
	if override == NoLayout {
		return nil, nil
	}
	if override != "" {
		layout := lookup("layouts/" + override)
		if layout == nil {
			return nil, fmt.Errorf("missing layout %q for %v", override, reflect.TypeFor[P]())
		}
		return layout, nil
	}
	for t := reflect.TypeFor[P](); t != nil && t.Elem() != reflect.TypeFor[Controller](); {
		parent, err := parentController(t)
		if err != nil {
			return nil, err
		}
		name := naming.Snake(strings.TrimSuffix(t.Elem().Name(), "Controller"))
		if name == "application" {
			break
		}
		if name != "" {
			if layout := lookup("layouts/" + name); layout != nil {
				return layout, nil
			}
		}
		t = parent
	}
	return lookup("layouts/application"), nil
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
