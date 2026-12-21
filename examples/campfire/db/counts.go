// Package database holds Campfire's SQLite schema and its repair procedures.
package database

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"strings"

	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

//go:embed migrate/*.sql
var Migrations embed.FS

// EnsureMessageCounts leaves healthy databases read-only during startup.
// A SQLite table rebuild can drop triggers without changing migration history.
func EnsureMessageCounts(ctx context.Context, db *sql.DB) error {
	file, err := Migrations.ReadFile("migrate/20261216224700_message_counts.sql")
	if err != nil {
		return err
	}
	_, rest, start := strings.Cut(string(file), "-- Repair message counts")
	repair, _, end := strings.Cut(rest, "---- create above / drop below ----")
	if !start || !end {
		return errors.New("missing message count repair SQL")
	}
	conn := sqlite.Wrap(db)
	installed := func(reader record.DB) (bool, error) {
		return countsInstalled(ctx, reader, repair)
	}
	if ok, err := installed(conn); err != nil || ok {
		return err
	}
	// The pool uses BEGIN IMMEDIATE. Recheck after acquiring the writer
	// so a simultaneous worker start does not repeat a full recount.
	return conn.Transaction(ctx, func(tx record.Tx) error {
		if ok, err := installed(tx); err != nil || ok {
			return err
		}
		if err := dropCountTrigger(ctx, tx); err != nil {
			return err
		}
		if err := dropUncountTrigger(ctx, tx); err != nil {
			return err
		}
		if err := dropMoveTrigger(ctx, tx); err != nil {
			return err
		}
		// Replay the migration itself so repair and fresh installs share one definition.
		_, err := tx.Exec(ctx, repair)
		return err
	})
}
