// Command reindex rebuilds Campfire's full-text index after a bulk import.
package main

import (
	"context"
	"log"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/examples/once/internal/boot"
)

func main() {
	ctx := context.Background()
	db, err := boot.Database(ctx)
	if err != nil {
		log.Fatal(err)
	}
	err = domain.ReindexMessages(ctx, db)
	db.Close()
	if err != nil {
		log.Fatal(err)
	}
}
