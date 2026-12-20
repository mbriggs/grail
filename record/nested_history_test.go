package record_test

import (
	"cmp"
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
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

// Private experiment for an order line editor. The authorized
// parent comes from the operation, never from a submitted line.
type editOrder struct {
	ID, Total int64
	Version   int64 `db:"lock_version"`
}
type editLine struct {
	ID       int64
	Order    int64 `db:"order_id"`
	Units    int64
	Assignee int64
}
type lineInput struct{ ID, Units int64 }
type newLine struct{ Units int64 }
type linePlan struct {
	edits   []lineInput
	remove  []int64
	add     []newLine
	replace bool
}

func editLines(edits []lineInput, remove []int64, add ...newLine) linePlan {
	return linePlan{edits: edits, remove: remove, add: add}
}

func replaceLines(all []lineInput, add ...newLine) linePlan {
	return linePlan{edits: all, replace: true, add: add}
}

func (p linePlan) apply(current map[int64]int64) (map[int64]int64, error) {
	next := maps.Clone(current)
	if p.replace {
		clear(next)
	}
	seen := map[int64]bool{}
	for i, e := range p.edits {
		if _, ok := current[e.ID]; !ok || seen[e.ID] || e.Units <= 0 || e.Units > 1000 {
			return nil, fmt.Errorf("lines[%d] invalid", i)
		}
		seen[e.ID] = true
		next[e.ID] = e.Units
	}
	for i, id := range p.remove {
		if _, ok := next[id]; !ok || seen[id] {
			return nil, fmt.Errorf("remove[%d] invalid", i)
		}
		delete(next, id)
	}
	for i, line := range p.add {
		if line.Units <= 0 || line.Units > 1000 {
			return nil, fmt.Errorf("add[%d] invalid", i)
		}
	}
	return next, nil
}

type orderEditor[D any] struct {
	load   func(context.Context, D, int64) ([]editLine, error)
	begin  func(context.Context, func(D) error) error
	orders record.StoreFor[editOrder, D]
	lines  record.StoreFor[editLine, D]
}

func (e orderEditor[D]) save(ctx context.Context, id, version int64, plan linePlan) error {
	return e.saveWithin(ctx, id, version, plan, func(editLine) bool { return true })
}

// The actor comes from the session. This operation can edit existing
// assignments but cannot create lines or choose the assignee.
func (e orderEditor[D]) saveAssigned(ctx context.Context, id, version, actor int64, plan linePlan) error {
	if actor <= 0 || len(plan.add) != 0 {
		return errors.New("assignment required")
	}
	return e.saveWithin(ctx, id, version, plan, func(l editLine) bool { return l.Assignee == actor })
}

func (e orderEditor[D]) saveWithin(ctx context.Context, id, version int64, plan linePlan, authorized func(editLine) bool) error {
	return e.begin(ctx, func(tx D) error {
		rows, err := e.load(ctx, tx, id)
		if err != nil {
			return err
		}
		// Check after loading so a concurrent removal cannot look like bad input.
		key := []any{id, version}
		if _, err = e.orders.Update(ctx, tx, key); err != nil {
			return err
		}
		var total int64
		current := map[int64]int64{}
		for _, r := range rows {
			if authorized(r) {
				current[r.ID] = r.Units
			} else {
				total += r.Units
			}
		}
		next, err := plan.apply(current)
		if err != nil || (len(plan.add) == 0 && maps.Equal(current, next)) {
			return err
		}
		for _, line := range plan.add {
			total += line.Units
		}
		for _, n := range next {
			total += n
		}
		// Every child writer must win the parent version, even on a net-zero edit.
		if _, err = e.orders.Update(ctx, tx, key, arel.Column[*editOrder, int64]("total").Set(total)); err != nil {
			return err
		}
		for _, child := range slices.Sorted(maps.Keys(current)) {
			n, keep := next[child]
			if !keep {
				_, err = e.lines.Destroy(ctx, tx, id, child)
			} else if n != current[child] {
				_, err = e.lines.Update(ctx, tx, []any{id, child}, arel.Column[*editLine, int64]("units").Set(n))
			}
			if err != nil {
				return err
			}
		}
		for _, line := range plan.add {
			_, err = e.lines.Create(ctx, tx, arel.Column[*editLine, int64]("order_id").Set(id), arel.Column[*editLine, int64]("units").Set(line.Units))
			if err != nil {
				return err
			}
		}
		return nil
	})
}

type orderForm struct {
	lines []editLine
	id    int64
}

const resetOrders = `DELETE FROM lines; DELETE FROM orders;
 INSERT INTO orders VALUES(1,5,0),(2,4,0);
 INSERT INTO lines VALUES(1,1,2,10),(2,1,3,20),(3,2,4,10);`

// Interleave after the version read and before the conditional parent
// update. All lines have already been read, so an intervening reassignment
// can only be detected by the write itself.
func (e orderEditor[D]) editDuringTransfer(ctx context.Context, transfer func()) error {
	return e.saveWithin(ctx, 1, 0, editLines([]lineInput{{1, 8}}, nil), func(line editLine) bool {
		if line.ID == 1 {
			transfer()
		}
		return line.Assignee == 10
	})
}

func (e orderEditor[D]) checkTransfer(t *testing.T, db D, expected editLine, total int64) {
	t.Helper()
	ctx := t.Context()
	order, err := e.orders.Find(ctx, db, 1)
	if err != nil || order != (editOrder{1, total, 1}) {
		t.Fatalf("order after competing writes: %+v %v", order, err)
	}
	line, err := e.lines.Find(ctx, db, 1, 1)
	if err != nil || line != expected {
		t.Fatalf("line after competing writes: %+v %v, want %+v", line, err, expected)
	}
}

func TestNestedHistories(t *testing.T) {
	const ddl = `CREATE TABLE orders(id INTEGER PRIMARY KEY,total INTEGER NOT NULL,lock_version INTEGER NOT NULL);
 CREATE TABLE lines(id INTEGER %s PRIMARY KEY,order_id INTEGER NOT NULL REFERENCES orders,units INTEGER NOT NULL CONSTRAINT allowed_units CHECK(units<>13),assignee INTEGER NOT NULL DEFAULT 0);`
	ok, ow := []string{"id"}, []string{"total"}
	lk, lw := []string{"order_id", "id"}, []string{"order_id", "units"}
	parent := arel.Column[*editLine, int64]("order_id")
	assigned := arel.Column[*editLine, int64]("assignee").Eq(10)
	key := func(o *orderForm) []arel.Argument { return []arel.Argument{arel.Arg("pg_catalog", "int4", o.id)} }
	attach := func(o *orderForm, rows []editLine) { o.lines = rows }
	t.Run("postgres", func(t *testing.T) {
		ctx := t.Context()
		db := testdb.Postgres(t)
		exec := func(s string) {
			if _, err := db.Exec(ctx, s); err != nil {
				t.Fatal(err)
			}
		}
		exec(fmt.Sprintf(ddl, "GENERATED BY DEFAULT AS IDENTITY (START WITH 4)"))
		e := orderEditor[record.DB]{
			orders: record.NewStore[editOrder]("", "orders", ok, ow, nil).WithLockVersion(),
			lines:  record.NewStore[editLine]("", "lines", lk, lw, nil),
			load: func(ctx context.Context, tx record.DB, id int64) ([]editLine, error) {
				return record.From[editLine]("", "lines").Where(parent.Eq(id)).All(ctx, tx)
			},
			begin: func(ctx context.Context, f func(record.DB) error) error {
				return record.TransactionFunc(ctx, db, func(tx pgx.Tx) error { return f(tx) })
			},
		}
		t.Run("transfer", func(t *testing.T) {
			if _, err := db.Exec(t.Context(), resetOrders); err != nil {
				t.Fatal(err)
			}
			// Commit both changes on a separate session while the editor holds
			// its snapshot of the line. One statement keeps the transfer atomic.
			config := db.Config().ConnConfig
			config.RuntimeParams["lock_timeout"] = "2s"
			other, err := pgx.ConnectConfig(t.Context(), config)
			if err != nil {
				t.Fatal(err)
			}
			defer testcases.CloseContext(t, other)
			err = e.editDuringTransfer(t.Context(), func() {
				var actor int64
				scanErr := other.QueryRow(t.Context(), `WITH won AS (
      UPDATE orders SET lock_version=lock_version+1
      WHERE id=1 AND lock_version=0 RETURNING id
     )
     UPDATE lines SET assignee=20 FROM won
     WHERE lines.order_id=won.id AND lines.id=1 RETURNING assignee`).Scan(&actor)
				if scanErr != nil || actor != 20 {
					t.Fatalf("reassign: %d %v", actor, scanErr)
				}
			})
			if !errors.Is(err, record.ErrStale) {
				t.Fatalf("edit after reassignment: %v", err)
			}
			e.checkTransfer(t, db, editLine{1, 1, 2, 20}, 5)
		})
		edge := record.NewAssociation("order.lines", record.From[editLine]("", "lines"), []string{"order_id"}, key, attach).Where(assigned)
		nestedHistories[record.DB](t, e, db, exec, record.Callbacks, func(forms []orderForm) error { return record.Preload(ctx, db, forms, edge) })
	})
	t.Run("sqlite", func(t *testing.T) {
		ctx := t.Context()
		path := "file:" + filepath.Join(t.TempDir(), "orders.db") + "?_pragma=foreign_keys(1)"
		db, err := sql.Open("sqlite", path+"&_pragma=busy_timeout(5000)&_txlock=immediate")
		if err != nil {
			t.Fatal(err)
		}
		defer testcases.Close(t, db)
		exec := func(s string) {
			if _, err := db.ExecContext(ctx, s); err != nil {
				t.Fatal(err)
			}
		}
		exec("PRAGMA journal_mode=WAL")
		exec(fmt.Sprintf(ddl, ""))
		orders := sqlite.From("", "orders", []string{"id", "total", "lock_version"}, func(o *editOrder) []any { return []any{&o.ID, &o.Total, &o.Version} })
		lines := sqlite.From("", "lines", []string{"id", "order_id", "units", "assignee"}, func(l *editLine) []any { return []any{&l.ID, &l.Order, &l.Units, &l.Assignee} })
		e := orderEditor[sqlite.DB]{
			orders: sqlite.NewStore("", "orders", ok, ow, nil, orders).WithLockVersion(),
			lines:  sqlite.NewStore("", "lines", lk, lw, nil, lines),
			load: func(ctx context.Context, tx sqlite.DB, id int64) ([]editLine, error) {
				return lines.Where(parent.Eq(id)).All(ctx, tx)
			},
			begin: func(ctx context.Context, f func(sqlite.DB) error) error {
				_, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (int, error) { return 0, f(tx) })
				return err
			},
		}
		t.Run("transfer", func(t *testing.T) {
			if _, err := db.ExecContext(t.Context(), resetOrders); err != nil {
				t.Fatal(err)
			}
			other, err := sql.Open("sqlite", path+"&_pragma=busy_timeout(0)")
			if err != nil {
				t.Fatal(err)
			}
			defer testcases.Close(t, other)
			// The first statement in a reassignment must acquire the expected
			// version before changing permissions. BEGIN IMMEDIATE holds the writer.
			const claim = "UPDATE orders SET lock_version=lock_version+1 WHERE id=1 AND lock_version=0"
			attempted := false
			err = e.editDuringTransfer(t.Context(), func() {
				attempted = true
				_, execErr := other.ExecContext(t.Context(), claim)
				var sqliteErr interface{ Code() int }
				if !errors.As(execErr, &sqliteErr) || sqliteErr.Code() != 5 {
					t.Fatalf("want SQLITE_BUSY, got %v", execErr)
				}
			})
			if err != nil || !attempted {
				t.Fatalf("edit during transfer: attempted=%t, %v", attempted, err)
			}
			result, err := other.ExecContext(t.Context(), claim)
			if err != nil {
				t.Fatal(err)
			}
			if n, err := result.RowsAffected(); err != nil || n != 0 {
				t.Fatalf("stale reassignment claimed %d orders: %v", n, err)
			}
			e.checkTransfer(t, db, editLine{1, 1, 8, 10}, 11)
		})
		edge := sqlite.NewAssociation("order.lines", lines, []string{"order_id"}, key, attach).Where(assigned)
		nestedHistories[sqlite.DB](t, e, db, exec, sqlite.Callbacks, func(forms []orderForm) error { return sqlite.Preload(ctx, db, forms, edge) })
	})
}

func nestedHistories[D any](t *testing.T, e orderEditor[D], db D, exec func(string), callbacks func(D) record.TransactionCallbacks, preload func([]orderForm) error) {
	ctx := t.Context()
	reset := func() { exec(resetOrders) }
	checkVersion := func(version int64, want [2]int64, added ...lineInput) {
		t.Helper()
		total := want[0] + want[1]
		for _, line := range added {
			total += line.Units
		}
		for _, o := range []editOrder{{1, total, version}, {2, 4, 0}} {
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
				for _, line := range added {
					expected[line.ID] = line.Units
				}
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
	check := func(want [2]int64, added ...lineInput) {
		t.Helper()
		var version int64
		if want != [2]int64{2, 3} || len(added) > 0 {
			version = 1
		}
		checkVersion(version, want, added...)
	}
	destroyHistories(t, e, db, exec, callbacks, func(version int64) { checkVersion(version, [2]int64{2, 3}) })
	// The same order appears twice in a joined form. Its filtered collection
	// can be used for display but neither copy determines write authority.
	reset()
	forms := []orderForm{{id: 1}, {id: 1}}
	if err := preload(forms); err != nil {
		t.Fatal(err)
	}
	for _, form := range forms {
		if len(form.lines) != 1 || form.lines[0].ID != 1 {
			t.Fatalf("filtered form: %+v", form)
		}
	}
	for _, p := range []linePlan{
		editLines([]lineInput{{1, 6}, {2, 9}}, nil),
		editLines(nil, []int64{2}),
		replaceLines([]lineInput{{3, 7}}),
		replaceLines(nil, newLine{1}),
	} {
		if err := e.saveAssigned(ctx, 1, 0, 10, p); err == nil {
			t.Fatalf("out of scope: %+v", p)
		}
		check([2]int64{2, 3})
	}
	// A reassignment before submission invalidates the displayed authority.
	exec("UPDATE lines SET assignee=20 WHERE id=1")
	if err := e.saveAssigned(ctx, 1, 0, 10, editLines([]lineInput{{forms[0].lines[0].ID, 6}}, nil)); err == nil {
		t.Fatal("stale permission accepted")
	}
	check([2]int64{2, 3})
	// A newly assigned line did not appear on the original form. Rechecking
	// today's permissions alone would let replacement delete it by omission.
	reset()
	exec(`BEGIN;
 UPDATE orders SET lock_version=lock_version+1 WHERE id=1;
 UPDATE lines SET assignee=10 WHERE id=2;
 COMMIT;`)
	stale := replaceLines([]lineInput{{forms[1].lines[0].ID, 6}})
	if err := e.saveAssigned(ctx, 1, 0, 10, stale); !errors.Is(err, record.ErrStale) {
		t.Fatalf("scope expansion: %v", err)
	}
	checkVersion(1, [2]int64{2, 3})
	if err := preload(forms); err != nil || len(forms[0].lines) != 2 {
		t.Fatalf("expanded scope: %+v %v", forms, err)
	}
	for _, tc := range []struct {
		plan linePlan
		want [2]int64
	}{
		{editLines(nil, nil), [2]int64{2, 3}},
		{editLines([]lineInput{{1, 6}}, nil), [2]int64{6, 3}},
		{replaceLines(nil), [2]int64{0, 3}},
	} {
		reset()
		if err := e.saveAssigned(ctx, 1, 0, 10, tc.plan); err != nil {
			t.Fatal(err)
		}
		check(tc.want)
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
		message string
		plan    linePlan
	}{
		{plan: editLines([]lineInput{{1, 5}, {1, 6}}, nil), message: "lines[1] invalid"},
		{plan: replaceLines([]lineInput{{3, 5}}), message: "lines[0] invalid"},
		{plan: editLines([]lineInput{{1, 5}}, []int64{1}), message: "remove[0] invalid"},
		{plan: editLines(nil, []int64{2, 2}), message: "remove[1] invalid"},
		{plan: editLines(nil, nil, newLine{2}, newLine{0}), message: "add[1] invalid"},
		{plan: editLines([]lineInput{{0, 7}}, nil), message: "lines[0] invalid"},
		{plan: editLines(nil, []int64{99}), message: "remove[0] invalid"},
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
	// Reject the second insert after the first insert, removal and update.
	bad := editLines([]lineInput{{1, 5}}, []int64{2}, newLine{7}, newLine{13})
	if err := e.save(ctx, 1, 0, bad); err == nil || !strings.Contains(err.Error(), "allowed_units") {
		t.Fatalf("expected insert failure, got %v", err)
	}
	check([2]int64{2, 3})
	for _, plan := range []linePlan{
		editLines([]lineInput{{1, 5}}, []int64{2}, newLine{7}, newLine{7}),
		replaceLines([]lineInput{{1, 5}}, newLine{7}, newLine{7}),
	} {
		reset()
		if err := e.save(ctx, 1, 0, plan); err != nil {
			t.Fatal(err)
		}
		if err := e.save(ctx, 1, 0, plan); !errors.Is(err, record.ErrStale) {
			t.Fatalf("replay: %v", err)
		}
		rows, err := e.load(ctx, db, 1)
		if err != nil || len(rows) != 3 {
			t.Fatalf("mixed write: %+v %v", rows, err)
		}
		slices.SortFunc(rows, func(a, b editLine) int { return cmp.Compare(a.ID, b.ID) })
		if rows[1].ID <= 3 || rows[2].ID <= rows[1].ID {
			t.Fatalf("generated identities: %+v", rows)
		}
		check([2]int64{5, 0}, lineInput{rows[1].ID, 7}, lineInput{rows[2].ID, 7})
	}
	reset()
	start := make(chan struct{})
	type result struct {
		err   error
		index int
	}
	results := make(chan result, 2)
	for i := range 2 {
		go func() {
			<-start
			err := e.save(ctx, 1, 0, replaceLines([]lineInput{{int64(i + 1), 6}}))
			results <- result{index: i, err: err}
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
