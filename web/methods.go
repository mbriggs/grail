package web

import (
	"context"
	"net/http"
	"slices"
)

// Custom names controller actions outside the standard resource routes.
type Custom[P any] = map[string]func(P, context.Context) (Response, error)

// Methods binds the controller's resource actions by name. A method can be
// a method expression or a typed page's Run method. Other actions go in
// Custom and require an explicit route.
type Methods[P any] struct {
	Index, New, Create, Show, Edit, Update, Destroy func(P, context.Context) (Response, error)
	Custom                                          Custom[P]
}

// BindActions prepares a controller's filters once for all its actions.
// Invalid declarations panic at registration. HTTP wrappers run in the
// order supplied, before controller filters and action dispatch.
func BindActions[C any, P controllerPointer[C]](base C, methods Methods[P], wrap ...func(http.HandlerFunc) http.HandlerFunc) Actions {
	if err := checkController[C](); err != nil {
		panic(err)
	}
	for _, middleware := range wrap {
		if middleware == nil {
			panic("web: nil action wrapper")
		}
	}
	var actions Actions
	standard := []struct {
		method controllerAction[P]
		dest   *http.HandlerFunc
		name   string
	}{
		{name: "Index", method: methods.Index, dest: &actions.Index},
		{name: "New", method: methods.New, dest: &actions.New},
		{name: "Create", method: methods.Create, dest: &actions.Create},
		{name: "Show", method: methods.Show, dest: &actions.Show},
		{name: "Edit", method: methods.Edit, dest: &actions.Edit},
		{name: "Update", method: methods.Update, dest: &actions.Update},
		{name: "Destroy", method: methods.Destroy, dest: &actions.Destroy},
	}
	var names []string
	for _, entry := range standard {
		if _, ok := methods.Custom[entry.name]; ok {
			panic("web: reserved resource action " + entry.name)
		}
		if entry.method != nil {
			names = append(names, entry.name)
		}
	}
	for name := range methods.Custom {
		names = append(names, name)
	}
	slices.Sort(names)
	chains, err := controllerFilters[C](names)
	if err != nil {
		panic(err)
	}
	bind := func(name string, fn controllerAction[P]) http.HandlerFunc {
		h := handler(base, bindFiltered(chains, name, noted(fn)))
		for _, middleware := range slices.Backward(wrap) {
			h = middleware(h)
			if h == nil {
				panic("web: action wrapper returned nil")
			}
		}
		nameAction[C](h, name, fn)
		return h
	}
	for _, entry := range standard {
		if entry.method != nil {
			*entry.dest = bind(entry.name, entry.method)
		}
	}
	if len(methods.Custom) > 0 {
		actions.custom = make(map[string]http.HandlerFunc, len(methods.Custom))
		for name, fn := range methods.Custom {
			actions.custom[name] = bind(name, fn)
		}
	}
	return actions
}

// noted tells the development server when an action returns an error.
func noted[P controller](fn controllerAction[P]) controllerAction[P] {
	if fn == nil {
		return nil
	}
	return func(c P, ctx context.Context) (Response, error) {
		forgetReturn(c.currentRequest())
		response, err := fn(c, ctx)
		noteReturn(c.currentRequest(), err, fn)
		return response, err
	}
}

// Custom returns a named non-resource action. A typo fails at registration.
func (a Actions) Custom(name string) http.HandlerFunc {
	if h := a.custom[name]; h != nil {
		return h
	}
	panic("web: unknown custom action " + name)
}
