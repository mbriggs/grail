// Command reindex rebuilds Campfire's full-text index after a bulk import.
package main

import (
	"context"
	"errors"
	"log/slog"
	"os"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/boot"
)

func main() {
	ctx := context.Background()
	db, err := boot.Database(ctx)
	if err != nil {
		slog.Error("Campfire database unavailable", "error", err)
		os.Exit(1)
	}
	err = chat.ReindexMessages(ctx, db)
	err = errors.Join(err, db.Close())
	if err != nil {
		slog.Error("Campfire reindex failed", "error", err)
		os.Exit(1)
	}
}
