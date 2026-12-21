package record_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
	"github.com/mbriggs/grail/record/internal/core"
)

func TestLookupFailures(t *testing.T) {
	type item struct{}
	failure := errors.New("database failure")
	for _, tc := range []struct {
		name    string
		results []error
	}{
		{"read error", []error{failure}},
		{"insert error", []error{sql.ErrNoRows, failure}},
		{"fallback error", []error{sql.ErrNoRows, sql.ErrNoRows, failure}},
		{"deleted winner", []error{sql.ErrNoRows, sql.ErrNoRows, sql.ErrNoRows}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			scan := func(context.Context, int, arel.Statement) (item, error) {
				if calls == len(tc.results) {
					t.Fatal("unexpected retry")
				}
				calls++
				return item{}, tc.results[calls-1]
			}
			store := core.NewStoreFor("", "items", nil, []string{"code"}, nil, scan, sqlcore.ClockTimestamp[*item]())
			match := store.Table().Where(arel.Column[*item, string]("code").Eq("key"))
			_, created, err := store.FindOrCreate(t.Context(), 0, core.Lookup[item]{Match: match})
			if created || calls != len(tc.results) || !errors.Is(err, tc.results[len(tc.results)-1]) {
				t.Fatal(calls, created, err)
			}
		})
	}
}
