package arel_test

import (
	"database/sql"
	"fmt"
	"math/rand/v2"
	"regexp"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sim"
	"github.com/mbriggs/grail/internal/sqlcore"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
)

// Six records let a bit set serve as an oracle independent of the SQL
// compiler. No generated identifier or literal can contain a slot marker.
type treeRow struct{}
type rowSet uint8

const fullSet rowSet = 0b111111

var treeID = arel.Ordered[treeRow, int]{Column: "id"}
var treeSource = arel.From[treeRow]("", "tree_rows")

func treeLeaf(code byte) (arel.Predicate[treeRow], rowSet) {
	value := 1 + int(code&7)%6
	bit := rowSet(1) << (value - 1)
	switch (code >> 3) & 3 {
	case 0:
		return treeID.Eq(value), bit
	case 1:
		return treeID.In(value, 1, 6), bit | 1 | 32
	case 2:
		return treeID.Between(1, value), (bit << 1) - 1
	default:
		inner := treeSource.Where(treeID.Gte(value))
		return treeID.InQuery(treeID.SelectFrom(inner)), fullSet &^ (bit - 1)
	}
}

func treePredicate(data []byte) (arel.Predicate[treeRow], rowSet) {
	p, mask := treeLeaf(1)
	for _, code := range data[:min(len(data), 18)] {
		atom, rows := treeLeaf(code)
		if code&32 != 0 {
			atom = atom.Not()
			rows = fullSet &^ rows
		}
		if code&64 != 0 {
			p = p.Or(atom)
			mask |= rows
		} else {
			p = p.And(atom)
			mask &= rows
		}
		if code&128 != 0 {
			p = p.Not()
			mask = fullSet &^ mask
		}
	}
	return p, mask
}

type statementTree struct {
	visible, affected, final []int
	q                        arel.Select[treeRow]
	m                        arel.Mutation[treeRow]
	empty                    bool
}

func newStatementTree(flags byte, data []byte) statementTree {
	p, mask := treePredicate(data)
	var ids, final []int
	for i := range 6 {
		id := i + 1
		if mask&(1<<i) == 0 {
			final = append(final, id)
		} else {
			ids = append(ids, id)
			if flags&1 == 0 {
				final = append(final, id+70)
			}
		}
	}
	score := arel.Column[treeRow, int]("score")
	m := arel.Update[treeRow]("", "tree_rows").Set(score.Set(7))
	if flags&1 != 0 {
		m = arel.Delete[treeRow]("", "tree_rows")
	}
	m = m.Where(p).Returning(treeID)
	visible := slices.Clone(ids)
	order := treeID.Asc()
	if flags&2 != 0 {
		order = treeID.Desc()
		slices.Reverse(visible)
	}
	limit, offset := int(flags>>5), int(flags>>3)&3
	q := treeSource.Where(p).Order(order).Offset(offset).Limit(limit)
	visible = visible[min(offset, len(visible)):]
	visible = visible[:min(limit, len(visible))]
	if flags&4 != 0 {
		q = q.None()
		visible = nil
	}
	return statementTree{q: q, m: m, visible: visible, affected: ids, final: final, empty: flags&4 != 0 || limit == 0}
}

type sqlCall struct {
	text string
	args []any
}

var treeSlot = regexp.MustCompile(`[?$][0-9]+`)

func compileTree(t *testing.T, d arel.Dialect, build func(arel.Dialect) (string, []any, error)) sqlCall {
	t.Helper()
	text, args, err := build(d)
	if err != nil {
		if text != "" || args != nil {
			t.Fatalf("failed build returned partial SQL %q %v: %v", text, args, err)
		}
		t.Fatal(err)
	}
	slots := treeSlot.FindAllString(text, -1)
	if len(slots) != len(args) {
		t.Fatalf("bind count: %q %v", text, args)
	}
	marker := "$"
	if d == arel.SQLite {
		marker = "?"
	}
	for i, slot := range slots {
		if slot != fmt.Sprint(marker, i+1) {
			t.Fatalf("slot %d is %s in %q %v", i+1, slot, text, args)
		}
	}
	return sqlCall{text, args}
}

func (tree statementTree) compile(t *testing.T, d arel.Dialect) (sqlCall, sqlCall, sqlCall) {
	t.Helper()
	selection := treeID.SelectFrom(tree.q)
	read := compileTree(t, d, selection.BuildFor)
	exists := compileTree(t, d, tree.q.BuildExistsFor)
	write := compileTree(t, d, tree.m.BuildFor)
	if rows, known, err := sqlcore.KnownRows(selection); err != nil || tree.empty && !known || known && !slices.Equal(rows, tree.visible) {
		t.Fatalf("known rows %v, known=%t, error=%v for %q, expected %v", rows, known, err, read.text, tree.visible)
	}
	for _, invalid := range []func(arel.Dialect) (string, []any, error){
		tree.q.Limit(-1).BuildFor, tree.m.Where(arel.Predicate[treeRow]{}).BuildFor,
	} {
		if text, args, err := invalid(d); err == nil || text != "" || args != nil {
			t.Fatalf("invalid tree: %q %v %v", text, args, err)
		}
	}
	return read, exists, write
}

func treeFixture(t testing.TB, db *sql.DB) {
	t.Helper()
	db.SetMaxOpenConns(1)
	for _, stmt := range []string{"CREATE TABLE tree_rows(id INTEGER PRIMARY KEY,score INTEGER NOT NULL)", "INSERT INTO tree_rows VALUES (1,0),(2,0),(3,0),(4,0),(5,0),(6,0)"} {
		if _, err := db.ExecContext(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
}

func (c sqlCall) ids(t *testing.T, tx *sql.Tx) []int {
	t.Helper()
	rows, err := tx.QueryContext(t.Context(), c.text, c.args...)
	if err != nil {
		t.Fatalf("%q %v: %v", c.text, c.args, err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	var ids []int
	for rows.Next() {
		var id int
		if err = rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	return ids
}

func (tree statementTree) execute(t *testing.T, db *sql.DB, d arel.Dialect) {
	t.Helper()
	read, exists, write := tree.compile(t, d)
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Rollback(t, tx)
	if got := read.ids(t, tx); !slices.Equal(got, tree.visible) {
		t.Fatalf("%q %v returned %v, want %v", read.text, read.args, got, tree.visible)
	}
	var anyRow bool
	if err = tx.QueryRowContext(t.Context(), exists.text, exists.args...).Scan(&anyRow); err != nil || anyRow != (len(tree.visible) > 0) {
		t.Fatalf("%q %v: exists=%v, expected rows %v, err=%v", exists.text, exists.args, anyRow, tree.visible, err)
	}
	got := write.ids(t, tx)
	slices.Sort(got)
	if !slices.Equal(got, tree.affected) {
		t.Fatalf("%q %v changed %v, want %v", write.text, write.args, got, tree.affected)
	}
	// RETURNING only describes the affected IDs. Check the actual value
	// written to each surviving row as well.
	state := sqlCall{text: "SELECT id + 10 * score FROM tree_rows ORDER BY id"}
	if after := state.ids(t, tx); !slices.Equal(after, tree.final) {
		t.Fatalf("after %q %v: %v, want %v", write.text, write.args, after, tree.final)
	}
}

func FuzzStatementTrees(f *testing.F) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		f.Fatal(err)
	}
	defer testcases.Close(f, db)
	treeFixture(f, db)
	f.Add(byte(255), []byte{0, 60, 39})
	f.Add(byte(224), []byte{90, 37, 77, 38})
	f.Fuzz(func(t *testing.T, flags byte, data []byte) {
		tree := newStatementTree(flags, data)
		tree.compile(t, arel.PostgreSQL)
		tree.execute(t, db, arel.SQLite)
	})
}

func TestStatementTrees(t *testing.T) {
	pg := stdlib.OpenDBFromPool(testdb.Postgres(t))
	defer testcases.Close(t, pg)
	lite, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, lite)
	treeFixture(t, pg)
	treeFixture(t, lite)
	for code := range 256 {
		data := sim.Schedule(uint64(code), code%19, func(rng *rand.Rand) byte { return byte(rng.Uint32() & 255) })
		tree := newStatementTree(byte(code), data)
		tree.execute(t, pg, arel.PostgreSQL)
		tree.execute(t, lite, arel.SQLite)
	}
}
