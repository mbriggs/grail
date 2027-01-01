package web

import (
	"context"
	"net/http"
)

// Action registers one Show action in a test.
func Action[C any, P controllerPointer[C]](base C, action func(P, context.Context) (Response, error)) http.HandlerFunc {
	return BindActions(base, Methods[P]{Show: action}).Show
}

// Dispatch lets a test inspect an action failure before the HTTP error handler.
func Dispatch[C any, P controllerPointer[C]](w http.ResponseWriter, r *http.Request, c C, action func(P, context.Context) (Response, error)) error {
	if err := checkController[C](); err != nil {
		return err
	}
	chain, err := controllerFilters[C]([]string{"Show"})
	if err != nil {
		return err
	}
	return dispatch(w, r, P(&c), bindFiltered(chain, "Show", action), new(bool))
}

func ControllerLayout[C any](lookup func(string) error) (string, error) {
	return controllerLayout[C](lookup)
}
