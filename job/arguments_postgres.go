//go:build !grail_sqlite

package job

import (
	"context"

	"github.com/mbriggs/grail/record"
)

// Load accepts a generated finder or an application lookup with additional
// ownership checks. Pass the handler transaction or an explicit external pool.
func (r *Reference[M, K]) Load(ctx context.Context, db record.DB, find func(context.Context, record.DB, K) (M, error)) error {
	return r.Resolve(func(key K) (M, error) { return find(ctx, db, key) })
}

// LoadMany resolves distinct keys in first-seen order. Every input must
// resolve before any records are exposed. Repeated keys share a pointer.
func LoadMany[M any, K comparable](ctx context.Context, db record.DB, refs []Reference[M, K], find func(context.Context, record.DB, []K) (map[K]*M, error)) error {
	return ResolveMany(refs, func(keys []K) (map[K]*M, error) { return find(ctx, db, keys) })
}
