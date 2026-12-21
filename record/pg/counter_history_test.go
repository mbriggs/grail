package pg_test

import (
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/record/sqlite"
)

type tally struct {
	Updated *time.Time `db:"updated_at"`
	ID      int64
	Hits    int64
	Version int64 `db:"lock_version"`
}

func TestCounterHistories(t *testing.T) {
	withTallies(t, counterHistories, counterHistories)
}

type tallyHistory func(*testing.T, record.StoreFor[tally], record.DB, func(record.DB, func(record.DB) error) error)

func withTallies(t *testing.T, postgres tallyHistory, embedded tallyHistory) {

	const setup = "CREATE TABLE tallies(id INTEGER PRIMARY KEY, hits INTEGER, lock_version INTEGER, updated_at %s); INSERT INTO tallies VALUES(1,0,1,NULL)"
	key, writable, stamps := []string{"id"}, []string{"id", "hits", "updated_at"}, []string{"updated_at"}
	testcases.RunEngines(t, func(t *testing.T) {
		ctx := t.Context()
		db := testdb.Postgres(t)
		if _, err := db.Exec(ctx, fmt.Sprintf(setup, "timestamptz")); err != nil {
			t.Fatal(err)
		}
		store := pgStore[tally]("", "tallies", key, writable, stamps).WithLockVersion()
		postgres(t, store, pgdb.Wrap(db), func(parent record.DB, fn func(record.DB) error) error {
			return parent.Transaction(ctx, func(tx record.Tx) error { return fn(tx) })
		})
	}, func(t *testing.T) {
		ctx := t.Context()
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer testcases.Close(t, db)
		db.SetMaxOpenConns(1)
		if _, err := db.ExecContext(ctx, fmt.Sprintf(setup, "DATETIME")); err != nil {
			t.Fatal(err)
		}
		store := sqliteStore[tally]("", "tallies", key, writable, stamps).WithLockVersion()
		embedded(t, store, sqlite.Wrap(db), func(parent record.DB, fn func(record.DB) error) error {
			return parent.Transaction(ctx, func(tx record.Tx) error { return fn(tx) })
		})
	})
}

func counterHistories(t *testing.T, s record.StoreFor[tally], db record.DB, begin func(record.DB, func(record.DB) error) error) {
	runCase := testcases.Expect(t, 4*(1<<4))
	ctx := t.Context()
	add := record.Add(arel.NumericColumn[*tally, int64, int64, int64]("hits"), 1)
	// Each scope either performs a version-checked update or increments
	// the counter atomically. A stale final touch must roll back both writes.
	for _, delta := range []int64{-1, 0, 1, 2} {
		for mask := range 16 {
			runCase(fmt.Sprintf("delta=%+d/steps=%04b", delta, mask), func(t *testing.T) {
				before, err := s.Find(ctx, db, 1)
				if err != nil {
					t.Fatal(err)
				}
				at := time.Unix(100+int64(mask), 0).UTC()
				rollback, abort := mask&1 != 0, mask&2 != 0
				version := before.Version + delta
				increment := func(tx record.DB, checked bool, prior int64) error {
					if checked {
						_, updateErr := s.Update(ctx, tx, []any{1, before.Version + prior}, arel.Column[*tally, int64]("hits").Set(before.Hits+prior+1))
						return updateErr
					}
					_, updateCountersErr := s.UpdateCounters(ctx, tx, []any{1}, add)
					return updateCountersErr
				}
				writesDone := false
				err = begin(db, func(tx record.DB) error {
					beginErr := begin(tx, func(child record.DB) error {
						if incrementErr := increment(child, mask&4 != 0, 0); incrementErr != nil {
							return incrementErr
						}
						if rollback {
							return errAbortScope
						}
						return nil
					})
					if beginErr != nil && !errors.Is(beginErr, errAbortScope) {
						return beginErr
					}
					prior := int64(1)
					if rollback {
						prior = 0
					}
					if incrementErr := increment(tx, mask&8 != 0, prior); incrementErr != nil {
						return incrementErr
					}
					writesDone = true
					if abort {
						return errAbortScope
					}
					_, beginErr = s.TouchFields(ctx, tx, []any{1, version + prior + 1}, record.TouchOptions[tally]{Time: &at})
					return beginErr
				})
				if !writesDone {
					t.Fatalf("transaction stopped before both writes finished: %v", err)
				}
				var want error
				if abort {
					want = errAbortScope
				} else if delta != 0 {
					want = record.ErrStale
				}
				if !errors.Is(err, want) {
					t.Errorf("transaction: got %v want %v", err, want)
				}
				after, err := s.Find(ctx, db, 1)
				if err != nil {
					t.Fatal(err)
				}
				expected := before
				if want == nil {
					expected.Hits++
					if !rollback {
						expected.Hits++
					}
					expected.Version += expected.Hits - before.Hits + 1
					expected.Updated = &at
				}
				if after.Hits != expected.Hits || after.Version != expected.Version || !sameStamp(after.Updated, expected.Updated) {
					t.Fatalf("got %+v want %+v", after, expected)
				}
			})
		}
	}
}

func sameStamp(a, b *time.Time) bool { return a == b || a != nil && b != nil && a.Equal(*b) }

func TestUpsertTouchHistories(t *testing.T) {
	withTallies(t, upsertTouchHistories, upsertTouchHistories)
}

func upsertTouchHistories(t *testing.T, s record.StoreFor[tally], db record.DB, begin func(record.DB, func(record.DB) error) error) {
	runCase := testcases.Expect(t, 4*3*2)
	ctx := t.Context()
	id, hits := arel.Column[*tally, int64]("id"), arel.Column[*tally, int64]("hits")
	var nextID int64 = 1
	for _, tc := range []struct {
		name            string
		opts            record.UpsertOptions[tally]
		returned        int
		proposed, delta int64
	}{
		{"replace", record.UpsertOptions[tally]{}, 2, 1, 1},
		{"update_set", record.UpsertOptions[tally]{UpdateSet: record.Row[tally]{hits.SetExpr(hits.Expr().Add(2))}}, 2, 1, 2},
		{"filtered", record.UpsertOptions[tally]{UpdateWhere: []record.Predicate[tally]{id.Eq(0)}}, 1, 1, 0},
		{"unchanged", record.UpsertOptions[tally]{}, 2, 0, 0},
	} {
		for _, offset := range []int64{-1, 0, 1} {
			for _, rollback := range []bool{false, true} {
				runCase(fmt.Sprintf("%s/offset=%+d/rollback=%t", tc.name, offset, rollback), func(t *testing.T) {
					before, err := s.Find(ctx, db, 1)
					if err != nil {
						t.Fatal(err)
					}
					nextID++
					at := time.Unix(nextID, 0).UTC()
					batch := []record.Row[tally]{{id.Set(nextID), hits.Set(9)}, {id.Set(1), hits.Set(before.Hits + tc.proposed)}}
					err = begin(db, func(tx record.DB) error {
						beginErr := begin(tx, func(child record.DB) error {
							rows, upsertAllErr := s.UpsertAll(ctx, child, batch, tc.opts)
							if upsertAllErr != nil {
								return upsertAllErr
							}
							if len(rows) != tc.returned {
								t.Fatalf("unexpected upsert results: %+v", rows)
							}
							if rollback {
								return errAbortScope
							}
							return nil
						})
						if beginErr != nil && !errors.Is(beginErr, errAbortScope) {
							return beginErr
						}
						version := before.Version + offset
						if !rollback && tc.returned == 2 {
							version++
						}
						_, beginErr = s.TouchFields(ctx, tx, []any{before.ID, version}, record.TouchOptions[tally]{Time: &at})
						return beginErr
					})
					var wantErr error
					want := before
					if offset != 0 {
						wantErr = record.ErrStale
					} else {
						want.Updated = &at
						want.Version++
						if !rollback && tc.returned == 2 {
							want.Version++
							want.Hits += tc.delta
						}
					}
					if !errors.Is(err, wantErr) {
						t.Errorf("commit: got %v want %v", err, wantErr)
					}
					after, err := s.Find(ctx, db, before.ID)
					if err != nil || after.Version != want.Version || after.Hits != want.Hits || !sameStamp(after.Updated, want.Updated) {
						t.Errorf("after commit: got %+v, %v want %+v", after, err, want)
					}
					inserted, err := s.Find(ctx, db, nextID)
					if rollback || offset != 0 {
						if !errors.Is(err, sql.ErrNoRows) {
							t.Errorf("insert survived rollback: %+v, %v", inserted, err)
						}
					} else if err != nil || inserted.Hits != 9 || inserted.Version != 0 {
						t.Errorf("insert: %+v, %v", inserted, err)
					}
				})
			}
		}
	}
}
