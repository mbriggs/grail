package web

import (
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"strings"

	"github.com/mbriggs/grail/internal/naming"
)

func controllerLayout[C any](lookup func(string) error) (string, error) {
	return layoutFor(reflect.TypeFor[C](), lookup)
}

// layoutFor finds the closest conventional layout in the controller
// chain. Only a missing file allows a search on the next controller.
func layoutFor(controller reflect.Type, lookup func(string) error) (string, error) {
	chain, err := controllerChain(controller)
	if err != nil {
		return "", err
	}
	if chain == nil {
		return "", fmt.Errorf("%v must embed the controller by value", controller)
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

// controllerChain follows only value embeddings that lead to web.Controller.
// Ignore anonymous helper types and never follow a pointer into shared state.
func controllerChain(t reflect.Type) ([]reflect.Type, error) {
	if t == reflect.TypeFor[Controller]() {
		return []reflect.Type{}, nil
	}
	var chain []reflect.Type
	if t.Kind() == reflect.Struct {
		for field := range t.Fields() {
			if !field.Anonymous || field.Type.Kind() != reflect.Struct {
				continue
			}
			parents, err := controllerChain(field.Type)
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
