//go:build grail_sqlite

package migrate

import "context"

// Status reports file-backed migration state in SQLite-only builds.
func (r Runner) Status(ctx context.Context) ([]Status, error) {
	return r.sqliteStatus(ctx)
}
func (r Runner) Seed(ctx context.Context, body string) error {
	return r.sqliteSeed(ctx, body)
}
func (r Runner) run(ctx context.Context, req request) error {
	return r.sqliteRun(ctx, req)
}
func (r Runner) Initialize(ctx context.Context) error {
	return r.sqliteWrite(ctx, sqliteImmediate, r.sqliteInitialize)
}
func (r Runner) Dump(ctx context.Context, path string) error {
	_, err := r.sqliteDump(ctx, path, false)
	return err
}
func (r Runner) RefreshSnapshot(ctx context.Context, path string) (bool, error) {
	return r.sqliteDump(ctx, path, true)
}
func (r Runner) Load(ctx context.Context, path string) error {
	return r.sqliteLoad(ctx, path)
}
