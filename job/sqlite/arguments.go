package sqlitejob

import (
	"context"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record/sqlite"
)

// Load resolves a key using a generated finder or an application lookup.
// Pass the work transaction or an explicit pool for external handlers.
func Load[M, K any](ctx context.Context, db sqlite.DB, ref *job.Reference[M, K], find func(context.Context, sqlite.DB, K) (M, error)) error {
	return ref.Resolve(func(key K) (M, error) { return find(ctx, db, key) })
}
