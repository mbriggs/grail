package pgtest

import (
	"regexp"
	"strings"
	"testing"

	"github.com/mbriggs/grail/record"
)

var insertTable = regexp.MustCompile(`(?i)\bINSERT\s+INTO\s+((?:"[^"]+"|\w+)(?:\s*\.\s*(?:"[^"]+"|\w+))?)`)

const (
	giveTimes = `SELECT coalesce(string_agg(format('ALTER TABLE %s ALTER %I SET DEFAULT now()', a.attrelid::regclass, a.attname), ';'), ''),
 coalesce(string_agg(format('ALTER TABLE %s ALTER %I DROP DEFAULT', a.attrelid::regclass, a.attname), ';'), '')
FROM pg_attribute a
WHERE a.attrelid IN (SELECT to_regclass(name) FROM unnest($1::text[]) AS name)
 AND a.attname IN ('created_at', 'updated_at') AND a.attnotnull AND NOT a.atthasdef AND NOT a.attisdropped`
	// Changing a table fails while a deferred constraint still has rows to check.
	checkNow = "SET CONSTRAINTS ALL IMMEDIATE;"
)

// Seed runs SQL in a transaction, and an INSERT in it can leave out created_at and
// updated_at. They become now. The columns have no default before or after, so the
// application's own SQL still fails if it forgets them. The test ends if the SQL fails.
//
// It alters each such table, which locks it until the transaction ends. Parallel tests
// that share a database then wait for each other. Give them SQL with both times, and run
// it with db.Exec.
func Seed(t testing.TB, db record.DB, sql string, args ...any) {
	t.Helper()
	var tables []string
	for _, found := range insertTable.FindAllStringSubmatch(sql, -1) {
		tables = append(tables, strings.Join(strings.Fields(found[1]), " "))
	}
	err := db.Transaction(t.Context(), func(tx record.Tx) error {
		var add, drop string
		if err := record.ScanRow(t.Context(), tx, giveTimes, []any{tables}, &add, &drop); err != nil {
			return err
		}
		if add != "" {
			if _, err := tx.Exec(t.Context(), add); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(t.Context(), sql, args...); err != nil || add == "" {
			return err
		}
		_, err := tx.Exec(t.Context(), checkNow+drop)
		return err
	})
	if err != nil {
		t.Fatalf("pgtest: seed: %v", err)
	}
}
