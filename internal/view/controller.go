package view

import (
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"strings"

	"github.com/mbriggs/grail/internal/naming"
)

const NoLayout = "-"

// ControllerLayout inherits empty choices and requires named layouts to
// exist. Only a missing conventional layout allows a search on the next
// controller.
func ControllerLayout[C, Base any](lookup func(string) error, defaultName, override string) (string, error) {
	chain, err := ControllerChain(reflect.TypeFor[C](), reflect.TypeFor[Base]())
	if err != nil {
		return "", err
	}
	if chain == nil {
		return "", fmt.Errorf("%v must embed the controller by value", reflect.TypeFor[C]())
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

// ControllerChain follows only value embeddings that lead to web.Controller.
// Ignore anonymous helper types and never follow a pointer into shared state.
func ControllerChain(t, base reflect.Type) ([]reflect.Type, error) {
	if t == base {
		return []reflect.Type{}, nil
	}
	var chain []reflect.Type
	if t.Kind() == reflect.Struct {
		for field := range t.Fields() {
			if !field.Anonymous || field.Type.Kind() != reflect.Struct {
				continue
			}
			parents, err := ControllerChain(field.Type, base)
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
