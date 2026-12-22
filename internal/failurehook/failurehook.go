// Package failurehook lets webtest see why a request failed. The response
// and the log deliberately leave the error message out.
package failurehook

import "context"

type key struct{}

// With calls f with each unexpected request failure under ctx.
func With(ctx context.Context, f func(error)) context.Context {
	return context.WithValue(ctx, key{}, f)
}

// Notify passes err to the hook, if a test installed one.
func Notify(ctx context.Context, err error) {
	if f, ok := ctx.Value(key{}).(func(error)); ok && err != nil {
		f(err)
	}
}
