// Command repair-previews regenerates missing message thumbnails.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/boot"
)

func main() {
	ctx := context.Background()
	db, err := boot.Database(ctx)
	if err != nil {
		log.Fatal(err)
	}
	repaired, skipped, err := chat.RepairPreviews(ctx, db)
	err = errors.Join(err, db.Close())
	fmt.Printf("Repaired %d previews, skipped %d.\n", repaired, skipped)
	if err != nil {
		log.Fatal(err)
	}
}
