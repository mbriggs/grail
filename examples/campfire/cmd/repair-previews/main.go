// Command repair-previews regenerates missing message thumbnails.
package main

import (
	"context"
	"errors"
	"fmt"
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
	repaired, skipped, err := chat.RepairPreviews(ctx, db)
	err = errors.Join(err, db.Close())
	fmt.Printf("Repaired %d previews, skipped %d.\n", repaired, skipped)
	if err != nil {
		slog.Error("Campfire preview repair failed", "error", err)
		os.Exit(1)
	}
}
