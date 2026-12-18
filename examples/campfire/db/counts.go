// Package database holds Campfire's SQLite schema and its repair procedures.
package database

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"strings"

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
	installed := func(reader sqlite.DB) (bool, error) {
		var ok bool
		err := sqlite.ScanRow(ctx, reader, `SELECT count(*)=3 FROM sqlite_schema
 WHERE type='trigger' AND tbl_name='messages'
 AND name IN ('count_message','uncount_message','move_message')
 AND instr(?,sql||';')>0`, []any{repair}, &ok)
		return ok, err
	}
	if ok, err := installed(db); err != nil || ok {
		return err
	}
	// The pool uses BEGIN IMMEDIATE. Recheck after acquiring the writer
	// so a simultaneous worker start does not repeat a full recount.
	return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		if ok, err := installed(tx); err != nil || ok {
			return err
		}
		_, err := tx.ExecContext(ctx, `DROP TRIGGER IF EXISTS count_message;
 DROP TRIGGER IF EXISTS uncount_message;
 DROP TRIGGER IF EXISTS move_message;
 `+repair)
		return err
	})
}
