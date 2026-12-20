package record_test

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/internal/collection"
	"github.com/mbriggs/grail/record/sqlite"
	_ "modernc.org/sqlite"
)

// Deliberately use neither database column order nor field names.
type shipment struct {
	Revision *shipment `db:"-"`
	Note     *string
	Label    string
	Number   int64 `db:"id"`
	Version  int64 `db:"lock_version"`
}

var (
	number = arel.BindOrdered[*shipment, int64]("id")
	label  = arel.BindField[*shipment, string]("label")
	note   = arel.BindField[*shipment, string]("note")
)

func shipments() record.Definition[shipment] {
	return record.Definition[shipment]{
		Name: "shipments", Columns: []string{"label", "id", "note", "lock_version"},
		Keys: []string{"id"}, Writable: []string{"id", "label", "note"}, Versioned: true,
		Dest:      func(s *shipment) []any { return []any{&s.Label, &s.Number, &s.Note, &s.Version} },
		Snapshot:  func(s *shipment) { original := *s; s.Revision = &original },
		BatchKeys: []record.BatchKey{{Columns: []string{"id"}, Primary: true}},
		Cursors: map[string]func(*shipment) any{
			"id":    func(s *shipment) any { return s.Number },
			"label": func(s *shipment) any { return s.Label },
		},
	}
}

const shipmentsDDL = `CREATE TABLE shipments(
	id BIGINT PRIMARY KEY NOT NULL, label TEXT NOT NULL, note TEXT,
	extra TEXT, lock_version BIGINT NOT NULL DEFAULT 0
)`

func sqliteShipments(t testing.TB, setup string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	db.SetMaxOpenConns(1)
	if _, err = db.ExecContext(t.Context(), setup); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestCompactTable(t *testing.T) {
	view := shipments()
	view.View = true
	if record.AssociationStore(record.Table[shipment]{}) != nil || sqlite.AssociationStore(sqlite.Table[shipment]{}) != nil || record.AssociationStore(record.NewTable(view)) != nil || sqlite.AssociationStore(sqlite.NewTable(view)) != nil {
		t.Fatal("invalid association store")
	}
	isBox := arel.BindField[*parcel, string]("label").Eq("box")
	t.Run("postgres", func(t *testing.T) {
		db := testdb.Postgres(t)
		if _, err := db.Exec(t.Context(), shipmentsDDL); err != nil {
			t.Fatal(err)
		}
		table := record.NewTable(shipments())
		checkTable[record.DB, record.Execer](t, db, db, table, pgx.ErrNoRows)
		checkLocks(t, table.Collection, true)
		checkBuiltWrites(t, record.DB(db), table, func(stmt arel.Mutation[*shipment]) (int64, error) {
			tag, err := record.Exec(t.Context(), db, stmt)
			return tag.RowsAffected(), err
		})
		parcels := record.NewTable(parcelDefinition())
		boxes := record.RelationOf(parcels.Collection.Where(isBox))
		checkIndexedDecoder(t, record.DB(db), boxes.FindMany, pgx.ErrNoRows)
		view := shipments()
		view.View = true
		checkView(t, record.NewTable(view), record.DB(db), record.Execer(db))
	})
	t.Run("sqlite", func(t *testing.T) {
		db := sqliteShipments(t, shipmentsDDL)
		table := sqlite.NewTable(shipments())
		checkTable[sqlite.DB, sqlite.Execer](t, db, db, table, sql.ErrNoRows)
		checkLocks(t, table.Collection, false)
		checkBuiltWrites(t, sqlite.DB(db), table, func(stmt arel.Mutation[*shipment]) (int64, error) {
			return sqlite.Exec(t.Context(), db, stmt)
		})
		parcels := sqlite.NewTable(parcelDefinition())
		boxes := sqlite.RelationOf(parcels.Collection.Where(isBox))
		checkIndexedDecoder(t, sqlite.DB(db), boxes.FindMany, sql.ErrNoRows)
		view := shipments()
		view.View = true
		checkView(t, sqlite.NewTable(view), sqlite.DB(db), sqlite.Execer(db))
	})
}

func checkBuiltWrites[D, E any](t *testing.T, db D, table collection.Store[shipment, D, E], exec func(arel.Mutation[*shipment]) (int64, error)) {
	t.Helper()
	ctx := t.Context()
	lookup := record.Lookup[shipment]{Match: table.Collection.Where(number.Eq(24)).CreateWith(label.Set("bag"))}
	row, created, err := table.FindOrCreate(ctx, db, lookup)
	if err != nil || !created || row.Number != 24 || row.Revision == nil || row.Revision.Label != "bag" {
		t.Fatal(row, created, err)
	}
	apply := func(stmt arel.Mutation[*shipment], buildErr error) {
		t.Helper()
		if buildErr != nil {
			t.Fatal(buildErr)
		}
		if n, execErr := exec(stmt); execErr != nil || n != 1 {
			t.Fatal(n, execErr)
		}
	}
	apply(table.BuildInsert([]record.Row[shipment]{{number.Set(23), label.Set("crate")}},
		record.InsertOptions[shipment]{CreateFrom: table.Collection.CreateWith(note.Set("fragile"))}))
	apply(table.BuildUpsert([]record.Row[shipment]{{number.Set(23), label.Set("box"), note.Set("ignored")}},
		record.UpsertOptions[shipment]{UniqueBy: record.Targets[shipment]{number}, UpdateOnly: record.Targets[shipment]{label}}))
	lookup.Match = table.Collection.Where(number.Eq(23)).CreateWith(label.Set("late"))
	row, created, err = table.CreateOrFind(ctx, db, lookup)
	if err != nil || created || row.Revision == nil || row.Revision.Label != "box" || row.Note == nil || *row.Note != "fragile" {
		t.Fatal(row, created, err)
	}
}

// Indexed reads must use the positional decoder even without db tags.
type parcel struct {
	Title  string
	Number int64
	Saved  bool
}

func parcelDefinition() record.Definition[parcel] {
	return record.Definition[parcel]{
		Name: "shipments", Columns: []string{"id", "label"},
		Keys: []string{"id"}, Writable: []string{"id", "label"},
		Dest:      func(r *parcel) []any { return []any{&r.Number, &r.Title} },
		Snapshot:  func(r *parcel) { r.Saved = true },
		BatchKeys: []record.BatchKey{{Columns: []string{"id"}, Primary: true}},
		Cursors:   map[string]func(*parcel) any{"id": func(r *parcel) any { return r.Number }},
	}
}

func checkIndexedDecoder[D any](t *testing.T, db D, find func(context.Context, D, ...record.Key[parcel]) ([]parcel, error), missing error) {
	t.Helper()
	key := func(id int64) record.Key[parcel] { return record.NewKey[parcel](arel.Arg("pg_catalog", "int8", id)) }
	rows, err := find(t.Context(), db, key(23))
	if err != nil || len(rows) != 1 || rows[0] != (parcel{Number: 23, Title: "box", Saved: true}) {
		t.Fatal(rows, err)
	}
	if rows, err = find(t.Context(), db, key(24)); !errors.Is(err, missing) || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}

func checkView[D, E any](t *testing.T, view collection.Store[shipment, D, E], db D, write E) {
	t.Helper()
	ctx := t.Context()
	if _, err := view.Collection.Where(number.Eq(2)).DeleteAll(ctx, write); err == nil {
		t.Fatal("deleted from a read-only view")
	}
	if _, err := view.Create(ctx, db, number.Set(4), label.Set("late")); err == nil {
		t.Fatal("created a row through a view")
	}
	lookup := record.Lookup[shipment]{Match: view.Collection.Where(number.Eq(23)).CreateWith(label.Set("late"))}
	if _, _, err := view.FindOrCreate(ctx, db, lookup); err == nil {
		t.Fatal("allowed find or create through a view")
	}
	if _, _, err := view.CreateOrFind(ctx, db, lookup); err == nil {
		t.Fatal("allowed create or find through a view")
	}
	rows := []record.Row[shipment]{{number.Set(4), label.Set("late")}}
	if _, err := view.BuildInsert(rows, record.InsertOptions[shipment]{}); err == nil {
		t.Fatal("built insert through a view")
	}
	if _, err := view.BuildUpsert(rows, record.UpsertOptions[shipment]{UniqueBy: record.Targets[shipment]{number}}); err == nil {
		t.Fatal("built upsert through a view")
	}
	if _, err := view.InsertAll(ctx, db, nil, record.InsertOptions[shipment]{}); err == nil {
		t.Fatal("bulk insert through a view")
	}
}

func checkTable[D, E any](t *testing.T, db D, write E, table collection.Store[shipment, D, E], missing error) {
	t.Helper()
	ctx := t.Context()
	row, err := table.Create(ctx, db, number.Set(1), label.Set("tea"), note.Set("early"))
	if err != nil || row.Revision == nil || row.Revision.Label != "tea" || row.Version != 0 {
		t.Fatal(row, err)
	}
	loaded, err := table.Find(ctx, db, row.Number)
	if err != nil || loaded.Revision == nil || loaded.Note == nil || *loaded.Note != "early" {
		t.Fatal(loaded, err)
	}
	updated, err := table.Update(ctx, db, []any{row.Number, row.Version}, note.Null())
	if err != nil || updated.Revision == nil || updated.Version != 1 || updated.Note != nil {
		t.Fatal(updated, err)
	}
	if _, err = table.Update(ctx, db, []any{row.Number, row.Version}, label.Set("late")); !errors.Is(err, record.ErrStale) {
		t.Fatalf("stale update: %v", err)
	}
	if _, err = table.Destroy(ctx, db, row.Number, row.Version); !errors.Is(err, sqlite.ErrStale) {
		t.Fatalf("stale delete: %v", err)
	}
	checkBulkRows(t, db, table)
	q := table.Collection
	checkFinders(t, db, q, missing)
	checkBatchVisits(t, db, q)
	if _, err = q.UpdateAll(ctx, write, label.Set("unsafe")); err == nil {
		t.Fatal("unfiltered update")
	}
	if _, err = q.DeleteAll(ctx, write); err == nil {
		t.Fatal("unfiltered delete")
	}
	n, err := q.Where(number.Gte(2)).UpdateAll(ctx, write, label.Set("sent"))
	if err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if n, err = q.Where(label.Eq("sent")).DeleteAll(ctx, write); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if _, err = table.Destroy(ctx, db, updated.Number, updated.Version); err != nil {
		t.Fatal(err)
	}
	if _, err = table.Find(ctx, db, updated.Number); !errors.Is(err, missing) {
		t.Fatalf("missing: %v", err)
	}
}

func checkBulkRows[D, E any](t *testing.T, db D, table collection.Store[shipment, D, E]) {
	t.Helper()
	ctx := t.Context()
	opts := record.InsertOptions[shipment]{CreateFrom: table.Collection.Where(label.Eq("beans")).CreateWith(note.Set("box"))}
	rows, err := table.InsertAll(ctx, db, []record.Row[shipment]{{number.Set(1)}, {number.Set(2)}, {number.Set(3)}}, opts)
	if err != nil || len(rows) != 2 || rows[0].Revision == nil || rows[0].Label != "beans" || rows[0].Note == nil || *rows[0].Note != "box" {
		t.Fatal(rows, err)
	}
	in := []record.Row[shipment]{{number.Set(2), label.Set("fruit"), note.Set("bag")}}
	opts2 := record.UpsertOptions[shipment]{UniqueBy: record.Targets[shipment]{number}, UpdateOnly: record.Targets[shipment]{label}}
	rows, err = table.UpsertAll(ctx, db, in, opts2)
	if err != nil || len(rows) != 1 || rows[0].Revision == nil || rows[0].Label != "fruit" || rows[0].Note == nil || *rows[0].Note != "box" {
		t.Fatal(rows, err)
	}
	for _, keys := range []record.Targets[shipment]{{}, {nil}, {number, number}} {
		opts2.UniqueBy = keys
		if _, err := table.UpsertAll(ctx, db, in, opts2); err == nil {
			t.Fatal("invalid conflict target", keys)
		}
	}
	if _, err := table.UpsertAll(ctx, db, in, record.UpsertOptions[shipment]{UpdateWhere: []record.Predicate[shipment]{}}); err == nil {
		t.Fatal("lost empty update predicate")
	}
	if rows, err := table.InsertAll(ctx, db, nil, record.InsertOptions[shipment]{}); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}

func checkFinders[D, E any](t *testing.T, db D, q collection.Collection[shipment, D, E], missing error) {
	t.Helper()
	ctx := t.Context()
	filter := q.Where(number.Gte(2))
	rows, err := filter.Order(number.Desc()).Reorder(number.Asc()).Offset(1).Limit(1).All(ctx, db)
	if err != nil || len(rows) != 1 || rows[0].Number != 3 || rows[0].Revision == nil || rows[0].Revision.Label != "beans" {
		t.Fatal(rows, err)
	}
	if n, err := q.Distinct().Count(ctx, db); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	if ok, err := q.As("s").Exists(ctx, db); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if s, err := filter.First(ctx, db); err != nil || s.Number != 2 || s.Revision == nil {
		t.Fatal(s, err)
	}
	if s, err := filter.Last(ctx, db); err != nil || s.Number != 3 || s.Revision == nil {
		t.Fatal(s, err)
	}
	if s, err := filter.Where(number.Eq(2)).Sole(ctx, db); err != nil || s.Number != 2 {
		t.Fatal(s, err)
	}
	if _, err := filter.Sole(ctx, db); !errors.Is(err, record.ErrTooManyRows) {
		t.Fatal(err)
	}
	if _, err := filter.None().Take(ctx, db); !errors.Is(err, missing) {
		t.Fatal(err)
	}
	if rows, err := q.Limit(0).All(ctx, db); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	if _, err := q.Offset(-1).All(ctx, db); err == nil {
		t.Fatal("negative offset")
	}
	join := arel.On(arel.ColumnOf(number), arel.Query(filter.As("peer")), arel.ColumnOf(number))
	if rows, err := q.Join(join).All(ctx, db); err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if rows, err := q.All(cancelled, db); err == nil || rows != nil {
		t.Fatal(rows, err)
	}
}

func checkBatchVisits[D, E any](t *testing.T, db D, q collection.Collection[shipment, D, E]) {
	t.Helper()
	ctx := t.Context()
	opts := record.BatchOptions[shipment]{Size: 1, Order: []record.Order[shipment]{number.Desc()}, Start: &shipment{Number: 3}, Finish: &shipment{Number: 2}}
	var ids []int64
	err := q.FindEach(ctx, db, opts, func(s *shipment) error {
		if s.Revision == nil {
			t.Fatal("untracked cursor")
		}
		ids = append(ids, s.Number)
		s.Number = 0
		return nil
	})
	if err != nil || !slices.Equal(ids, []int64{3, 2}) {
		t.Fatal(ids, err)
	}
	ids = nil
	err = q.InBatches(ctx, db, opts, func(page collection.Collection[shipment, D, E]) error {
		s, readErr := page.Sole(ctx, db)
		if readErr != nil {
			return readErr
		}
		ids = append(ids, s.Number)
		return nil
	})
	if err != nil || !slices.Equal(ids, []int64{3, 2}) {
		t.Fatal(ids, err)
	}
	if q.FindEach(ctx, db, opts, nil) == nil || q.InBatches(ctx, db, opts, nil) == nil {
		t.Fatal("nil batch callback")
	}
}

func checkLocks[D, E any](t *testing.T, q collection.Collection[shipment, D, E], pg bool) {
	t.Helper()
	for _, locked := range []collection.Collection[shipment, D, E]{q.ForShare().SkipLocked(), q.ForKeyShare(), q.ForUpdate().NoWait(), q.ForNoKeyUpdate()} {
		text, _, err := locked.SQL()
		if pg && (err != nil || !strings.Contains(text, " FOR ")) || !pg && err == nil {
			t.Fatal(text, err)
		}
	}
}

// BenchmarkCollectionRead compares the full and compact adapters with the same
// projection, sort order, nullable scan destinations and revision capture.
func BenchmarkCollectionRead(b *testing.B) {
	const seed = shipmentsDDL + `;
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<100)
		INSERT INTO shipments(id,label,note) SELECT i,'tea','box' FROM n`
	d := shipments()
	b.Run("postgres", func(b *testing.B) {
		db := testdb.Postgres(b)
		if _, err := db.Exec(b.Context(), seed); err != nil {
			b.Fatal(err)
		}
		full := record.ProjectRecord(record.From[shipment]("", d.Name), record.Columns[shipment](d.Columns...)).WithSnapshot(d.Snapshot)
		small := record.NewTable(d).Collection
		measureReads(b, record.DB(db), full.Order(number.Asc()).All, small.Order(number.Asc()).All)
	})
	b.Run("sqlite", func(b *testing.B) {
		db := sqliteShipments(b, seed)
		full := sqlite.From("", d.Name, d.Columns, d.Dest).WithSnapshot(d.Snapshot)
		small := sqlite.NewTable(d).Collection
		measureReads(b, sqlite.DB(db), full.Order(number.Asc()).All, small.Order(number.Asc()).All)
	})
}

func measureReads[D any](b *testing.B, db D, full, compact func(context.Context, D) ([]shipment, error)) {
	for _, tc := range []struct {
		read func(context.Context, D) ([]shipment, error)
		name string
	}{{full, "relation"}, {compact, "collection"}} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				rows, err := tc.read(b.Context(), db)
				if err != nil || len(rows) != 100 || rows[99].Revision == nil || rows[99].Revision.Number != 100 {
					b.Fatal(len(rows), err)
				}
			}
		})
	}
}
