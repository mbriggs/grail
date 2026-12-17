// Package requestid shares the server-generated request ID without
// coupling HTTP handlers to the job queue.
package requestid

import "context"

type key struct{}

func With(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, key{}, id)
}

func Get(ctx context.Context) string {
	id, _ := ctx.Value(key{}).(string)
	return id
}
