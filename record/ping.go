package record

import (
	"context"
	"errors"
)

// Ping reports whether the database answers. It checks no tables. Use it for
// web.App.Ready.
func Ping(ctx context.Context, db DB) error {
	if db == nil {
		return errors.New("record: missing database")
	}
	_, err := db.Exec(ctx, "SELECT 1")
	return err
}
