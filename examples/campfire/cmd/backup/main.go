// Command backup takes a consistent copy while Campfire keeps running.
package main

import (
	"context"
	"errors"
	"log"
	"os"

	"github.com/mbriggs/grail/examples/campfire/internal/boot"
	"github.com/mbriggs/grail/record/sqlite"
)

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) != 1 || args[0] == "" {
		return errors.New("usage: backup NEW_FILE")
	}
	db, err := sqlite.Open(ctx, boot.DatabasePath())
	if err != nil {
		return err
	}
	defer db.Close()
	return sqlite.Backup(ctx, db, args[0])
}
