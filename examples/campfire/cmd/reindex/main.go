// Command reindex rebuilds Campfire's full-text index after a bulk import.
package main

import (
	"context"
	"errors"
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
	err = chat.ReindexMessages(ctx, db)
	err = errors.Join(err, db.Close())
	if err != nil {
		log.Fatal(err)
	}
}
