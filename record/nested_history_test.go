package record_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"grail/arel"
	"grail/internal/testdb"
	"grail/record"
	"grail/record/sqlite"
)

// Private experiment for an editor of existing order lines. The authorized
// parent comes from the operation, never from a submitted line.
type editOrder struct {
	ID, Total int64
	Version   int64 `db:"lock_version"`
}
type editLine struct {
	ID    int64
	Order int64 `db:"order_id"`
	Units int64
}
type lineInput struct{ ID, Units int64 }
type linePlan func(map[int64]int64) (map[int64]int64, error)

func editLines(edits []lineInput, remove []int64) linePlan {
	return func(current map[int64]int64) (map[int64]int64, error) {
		next := maps.Clone(current)
		seen := map[int64]bool{}
		for i, e := range edits {
			if _, ok := current[e.ID]; !ok || seen[e.ID] || e.Units <= 0 || e.Units > 1000 {
				return nil, fmt.Errorf("lines[%d] invalid", i)
			}
			seen[e.ID] = true
			next[e.ID] = e.Units
		}
		for i, id := range remove {
			if _, ok := next[id]; !ok || seen[id] {
				return nil, fmt.Errorf("remove[%d] invalid", i)
			}
			delete(next, id)
		}
		return next, nil
	}
}

func replaceLines(all []lineInput) linePlan {
	return func(current map[int64]int64) (map[int64]int64, error) {
		omitted := maps.Clone(current)
		for _, line := range all {
			delete(omitted, line.ID)
		}
		return editLines(all, slices.Sorted(maps.Keys(omitted)))(current)
	}
}

type orderEditor[D any] struct {
	orders record.StoreFor[editOrder, D]
	lines  record.StoreFor[editLine, D]
	load   func(context.Context, D, int64) ([]editLine, error)
	begin  func(func(D) error) error
}

func (e orderEditor[D]) save(ctx context.Context, id, version int64, plan linePlan) error {
	return e.begin(func(tx D) error {
		rows, err := e.load(ctx, tx, id)
		if err != nil {
			return err
		}
		// Check after loading so a concurrent removal cannot look like bad input.
		key := []any{id, version}
		if _, err = e.orders.Update(ctx, tx, key); err != nil {
			return err
		}
		current := map[int64]int64{}
		for _, r := range rows {
			current[r.ID] = r.Units
		}
		next, err := plan(current)
		if err != nil || maps.Equal(current, next) {
			return err
		}
		var total int64
		for _, n := range next {
			total += n
		}
		// Every child writer must win the parent version, even on a net-zero edit.
		if _, err = e.orders.Update(ctx, tx, key, arel.Column[editOrder, int64]("total").Set(total)); err != nil {
			return err
		}
		for _, child := range slices.Sorted(maps.Keys(current)) {
			n, keep := next[child]
			if !keep {
				_, err = e.lines.Destroy(ctx, tx, id, child)
			} else if n != current[child] {
				_, err = e.lines.Update(ctx, tx, []any{id, child}, arel.Column[editLine, int64]("units").Set(n))
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func TestNestedHistories(t *testing.T) {
	ctx := t.Context()
	const ddl = `CREATE TABLE orders(id INTEGER PRIMARY KEY,total INTEGER NOT NULL,lock_version INTEGER NOT NULL);
 CREATE TABLE lines(id INTEGER PRIMARY KEY,order_id INTEGER REFERENCES orders,units INTEGER NOT NULL CONSTRAINT allowed_units CHECK(units<>13));`
	ok, ow := []string{"id"}, []string{"total"}
	lk, lw := []string{"order_id", "id"}, []string{"units"}
	parent := arel.Column[editLine, int64]("order_id")
	t.Run("postgres", func(t *testing.T) {
		db := testdb.Postgres(t)
		exec := func(s string) {
			if _, err := db.Exec(ctx, s); err != nil {
				t.Fatal(err)
			}
		}
		exec(ddl)
		e := orderEditor[record.DB]{
			record.NewStore[editOrder]("", "orders", ok, ow, nil).WithLockVersion(),
			record.NewStore[editLine]("", "lines", lk, lw, nil),
			func(ctx context.Context, tx record.DB, id int64) ([]editLine, error) {
				return record.From[editLine]("", "lines").Where(parent.Eq(id)).All(ctx, tx)
			},
			func(f func(record.DB) error) error {
				return record.TransactionFunc(ctx, db, func(tx pgx.Tx) error { return f(tx) })
			},
		}
		nestedHistories[record.DB](t, e, db, exec)
	})
	t.Run("sqlite", func(t *testing.T) {
		db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "orders.db")+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		exec := func(s string) {
			if _, err := db.ExecContext(ctx, s); err != nil {
				t.Fatal(err)
			}
		}
		exec("PRAGMA journal_mode=WAL")
		exec(ddl)
		orders := sqlite.From("", "orders", []string{"id", "total", "lock_version"}, func(o *editOrder) []any { return []any{&o.ID, &o.Total, &o.Version} })
		lines := sqlite.From("", "lines", []string{"id", "order_id", "units"}, func(l *editLine) []any { return []any{&l.ID, &l.Order, &l.Units} })
		e := orderEditor[sqlite.DB]{
			sqlite.NewStore("", "orders", ok, ow, nil, orders).WithLockVersion(),
			sqlite.NewStore("", "lines", lk, lw, nil, lines),
			func(ctx context.Context, tx sqlite.DB, id int64) ([]editLine, error) {
				return lines.Where(parent.Eq(id)).All(ctx, tx)
			},
			func(f func(sqlite.DB) error) error {
				_, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (int, error) { return 0, f(tx) })
				return err
			},
		}
		nestedHistories[sqlite.DB](t, e, db, exec)
	})
}

func nestedHistories[D any](t *testing.T, e orderEditor[D], db D, exec func(string)) {
	ctx := t.Context()
	reset := func() {
		exec(`DELETE FROM lines; DELETE FROM orders;
 INSERT INTO orders VALUES(1,5,0),(2,4,0);
 INSERT INTO lines VALUES(1,1,2),(2,1,3),(3,2,4);`)
	}
	check := func(want [2]int64) {
		t.Helper()
		var version int64
		if want != [2]int64{2, 3} {
			version = 1
		}
		for _, o := range []editOrder{{1, want[0] + want[1], version}, {2, 4, 0}} {
			got, err := e.orders.Find(ctx, db, o.ID)
			if err != nil || got != o {
				t.Fatalf("order got %+v %v want %+v", got, err, o)
			}
			rows, err := e.load(ctx, db, o.ID)
			if err != nil {
				t.Fatal(err)
			}
			expected := map[int64]int64{3: 4}
			if o.ID == 1 {
				expected = map[int64]int64{}
				for i, n := range want {
					if n > 0 {
						expected[int64(i+1)] = n
					}
				}
			}
			for _, r := range rows {
				if r.Order != o.ID || expected[r.ID] != r.Units {
					t.Fatalf("unexpected line %+v want %v", r, expected)
				}
				delete(expected, r.ID)
			}
			if len(expected) != 0 {
				t.Fatalf("missing %v", expected)
			}
		}
	}
	// Each position independently omitted, submitted unchanged, changed or removed.
	for _, mode := range []string{"patch", "replace"} {
		states := 3
		if mode == "patch" {
			states = 4
		}
		for a := range states {
			for b := range states {
				reset()
				var edits []lineInput
				var remove []int64
				var want [2]int64
				for i, state := range []int{a, b} {
					id := int64(i + 1)
					switch state {
					case 0:
						if mode == "patch" {
							want[i] = id + 1
						}
					case 1, 2:
						n := id + 1
						if state == 2 {
							n = 4 - id
						}
						edits = append(edits, lineInput{id, n})
						want[i] = n
					case 3:
						remove = append(remove, id)
					}
				}
				plan := editLines(edits, remove)
				if mode == "replace" {
					plan = replaceLines(edits)
				}
				if err := e.save(ctx, 1, 0, plan); err != nil {
					t.Fatalf("%s %d %d: %v", mode, a, b, err)
				}
				check(want)
			}
		}
	}
	reset()
	for _, tc := range []struct {
		plan    linePlan
		message string
	}{
		{editLines([]lineInput{{1, 5}, {1, 6}}, nil), "lines[1] invalid"},
		{replaceLines([]lineInput{{3, 5}}), "lines[0] invalid"},
		{editLines([]lineInput{{1, 5}}, []int64{1}), "remove[0] invalid"},
		{editLines(nil, []int64{2, 2}), "remove[1] invalid"},
		{editLines(nil, []int64{99}), "remove[0] invalid"},
	} {
		if err := e.save(ctx, 1, 0, tc.plan); err == nil || err.Error() != tc.message {
			t.Fatalf("got %v want %s", err, tc.message)
		}
		check([2]int64{2, 3})
	}
	// Force a database failure after both the parent and first child changed.
	if err := e.save(ctx, 1, 0, editLines([]lineInput{{1, 5}, {2, 13}}, nil)); err == nil || !strings.Contains(err.Error(), "allowed_units") {
		t.Fatalf("expected allowed_units violation, got %v", err)
	}
	check([2]int64{2, 3})
	start := make(chan struct{})
	type result struct {
		index int
		err   error
	}
	results := make(chan result, 2)
	for i := range 2 {
		go func() {
			<-start
			err := e.save(ctx, 1, 0, replaceLines([]lineInput{{int64(i + 1), 6}}))
			results <- result{i, err}
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a.err != nil {
		a, b = b, a
	}
	if a.err != nil || !errors.Is(b.err, record.ErrStale) {
		t.Fatalf("competing replacements: %v, %v", a.err, b.err)
	}
	var want [2]int64
	want[a.index] = 6
	check(want)
}
