package pg_test

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"

	pgdb "github.com/mbriggs/grail/record/pg"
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
	if record.AssociationStore(record.Table[shipment]{}) != nil || record.AssociationStore(record.NewTable(view)) != nil || record.AssociationStore(sqliteTable(view)) != nil {
		t.Fatal("invalid association store")
	}
	isBox := arel.BindField[*parcel, string]("label").Eq("box")
	t.Run("postgres", func(t *testing.T) {
		db := testdb.Postgres(t)
		if _, err := db.Exec(t.Context(), shipmentsDDL); err != nil {
			t.Fatal(err)
		}
		table := record.NewTable(shipments())
		checkTable(t, pgdb.Wrap(db), pgdb.Wrap(db), table, sql.ErrNoRows)
		checkLocks(t, table.Collection, true)
		checkBuiltWrites(t, pgdb.Wrap(db), table, func(stmt arel.Mutation[*shipment]) (int64, error) {
			tag, err := pgdb.Exec(t.Context(), db, stmt)
			return tag.RowsAffected(), err
		})
		parcels := record.NewTable(parcelDefinition())
		boxes := parcels.Where(isBox)
		checkIndexedDecoder(t, pgdb.Wrap(db), boxes.FindMany, sql.ErrNoRows)
		view := shipments()
		view.View = true
		checkView(t, record.NewTable(view), pgdb.Wrap(db), pgdb.Wrap(db))
	})
	t.Run("sqlite", func(t *testing.T) {
		db := sqliteShipments(t, shipmentsDDL)
		table := sqliteTable(shipments())
		checkTable(t, sqlite.Wrap(db), sqlite.Wrap(db), table, sql.ErrNoRows)
		checkLocks(t, table.Collection, false)
		checkBuiltWrites(t, sqlite.Wrap(db), table, func(stmt arel.Mutation[*shipment]) (int64, error) {
			return record.Exec(t.Context(), sqlite.Wrap(db), stmt)
		})
		parcels := sqliteTable(parcelDefinition())
		boxes := parcels.Where(isBox)
		checkIndexedDecoder(t, sqlite.Wrap(db), boxes.FindMany, sql.ErrNoRows)
		view := shipments()
		view.View = true
		checkView(t, sqliteTable(view), sqlite.Wrap(db), sqlite.Wrap(db))
	})
}

func checkBuiltWrites(t *testing.T, db record.DB, table record.Table[shipment], exec func(arel.Mutation[*shipment]) (int64, error)) {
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

func checkIndexedDecoder(t *testing.T, db record.DB, find func(context.Context, record.DB, ...record.Key[parcel]) ([]parcel, error), missing error) {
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

func checkView(t *testing.T, view record.Table[shipment], db record.DB, write record.DB) {
	t.Helper()
	ctx := t.Context()
	if _, err := view.Collection.Where(number.Eq(2)).DeleteAll(ctx, write); err == nil {
		t.Fatal("deleted from a read-only view")
	}
	if _, err := view.DestroyWhere(ctx, db, view.Collection.Where(number.Eq(2)), int64(2), int64(0)); err == nil {
		t.Fatal("deleted one row from a read-only view")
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

func checkTable(t *testing.T, db record.DB, write record.DB, table record.Table[shipment], missing error) {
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
	if _, err = table.Destroy(ctx, db, row.Number, row.Version); !errors.Is(err, record.ErrStale) {
		t.Fatalf("stale delete: %v", err)
	}
	checkScopedDelete(t, db, table)
	checkBulkRows(t, db, table)
	q := table.Collection
	checkFinders(t, db, q, missing)
	checkCollectionPages(t, db, q)
	checkCollectionKeys(t, db, q)
	checkCollectionGroups(t, db, q)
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

type otherDialect struct{ record.DB }

func (db otherDialect) Dialect() arel.Dialect {
	if db.DB.Dialect() == arel.SQLite {
		return arel.PostgreSQL
	}
	return arel.SQLite
}

// checkScopedDelete leaves the table as it found it. Shipments with the same
// label stand in for the children of one parent.
func checkScopedDelete(t *testing.T, db record.DB, table record.Table[shipment]) {
	t.Helper()
	ctx := t.Context()
	for _, id := range []int64{7, 8} {
		if _, err := table.Create(ctx, db, number.Set(id), label.Set("ours")); err != nil {
			t.Fatal(err)
		}
	}
	ours := table.Where(label.Eq("ours"))
	misses := map[string]struct {
		scope   arel.Scope[*shipment]
		version int64
	}{
		"another parent": {table.Where(label.Eq("theirs")), 0},
		"old version":    {ours, 1},
	}
	for name, miss := range misses {
		if _, err := table.DestroyWhere(ctx, db, miss.scope, int64(7), miss.version); !errors.Is(err, record.ErrStale) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// None never reaches the database.
	if _, err := table.DestroyWhere(ctx, nil, ours.None(), int64(7), int64(0)); !errors.Is(err, record.ErrStale) {
		t.Error("none:", err)
	}
	if _, err := table.DestroyWhere(ctx, otherDialect{db}, ours.None(), int64(7), int64(0)); !errors.Is(err, record.ErrDialectMismatch) {
		t.Error("another database:", err)
	}
	for name, scope := range map[string]arel.Scope[*shipment]{
		"missing": nil, "limit": ours.Limit(1), "offset": ours.Offset(1), "order": ours.Order(number.Asc()),
		"distinct": ours.Distinct(), "alias": ours.As("s"), "group": ours.GroupBy(arel.ColumnOf(note)), "lock": ours.ForUpdate(),
		"whole table":   table,
		"another table": arel.From[*shipment]("", "parcels").Where(label.Eq("ours")),
	} {
		if _, err := table.DestroyWhere(ctx, db, scope, int64(7), int64(0)); err == nil || errors.Is(err, record.ErrStale) {
			t.Errorf("accepted %s: %v", name, err)
		}
	}
	if _, err := table.DestroyWhere(ctx, db, ours, int64(7)); err == nil {
		t.Error("deleted without a version")
	}
	if n, err := ours.Count(ctx, db); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	// The key must apply to both sides of an OR.
	either := table.Where(label.Eq("ours").Or(label.Eq("theirs")))
	row, err := table.DestroyWhere(ctx, db, either, int64(7), int64(0))
	if err != nil || row.Number != 7 || row.Revision == nil {
		t.Fatal(row, err)
	}
	if n, err := ours.Count(ctx, db); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if _, err := table.DestroyWhere(ctx, db, ours, int64(8), int64(0)); err != nil {
		t.Fatal(err)
	}
}

// A row can move to another parent while its delete waits for the row's lock.
func TestScopedDeleteAfterMove(t *testing.T) {
	pool := testdb.Postgres(t)
	ctx := t.Context()
	run := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := pool.Exec(ctx, shipmentsDDL+"; INSERT INTO shipments(id,label) VALUES(1,'ours')")
	run(err)
	holder, err := pool.Begin(ctx)
	run(err)
	defer func() { _ = holder.Rollback(context.WithoutCancel(ctx)) }()
	_, err = holder.Exec(ctx, "UPDATE shipments SET label='theirs' WHERE id=1")
	run(err)
	waiting, err := pool.Begin(ctx)
	run(err)
	defer func() { _ = waiting.Rollback(context.WithoutCancel(ctx)) }()
	parcels := record.NewTable(parcelDefinition())
	ours := parcels.Where(arel.BindField[*parcel, string]("label").Eq("ours"))
	pid := waiting.Conn().PgConn().PID()
	done := make(chan error, 1)
	go func() {
		_, err := parcels.DestroyWhere(ctx, pgdb.WrapTx(waiting), ours, int64(1))
		done <- err
	}()
	testdb.WaitForBlock(t, ctx, holder, pid, done)
	run(holder.Commit(ctx))
	if err := <-done; !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("deleted another parent's row", err)
	}
}

func checkBulkRows(t *testing.T, db record.DB, table record.Table[shipment]) {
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

func checkFinders(t *testing.T, db record.DB, q record.Collection[shipment], missing error) {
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

// The same page determines cardinality, membership and positions.
func checkCollectionPages(t *testing.T, db record.DB, q record.Collection[shipment]) {
	t.Helper()
	ctx := t.Context()
	page := q.Order(number.Desc()).Offset(1)
	if one, err := page.Limit(1).One(ctx, db); err != nil || !one {
		t.Fatal(one, err)
	}
	if many, err := page.Many(ctx, db); err != nil || !many {
		t.Fatal(many, err)
	}
	if found, err := page.Contains(ctx, db, shipment{Number: 3}); err != nil || found {
		t.Fatal(found, err)
	}
	head, err := page.FirstN(ctx, db, 1)
	if err != nil || len(head) != 1 || head[0].Number != 2 {
		t.Fatal(head, err)
	}
	tail, err := page.LastN(ctx, db, 1)
	if err != nil || len(tail) != 1 || tail[0].Number != 1 {
		t.Fatal(tail, err)
	}
	if row, err := page.Nth(ctx, db, -1); err != nil || row.Number != tail[0].Number || row.Revision == nil {
		t.Fatal(row, err)
	}
	if row, err := q.InOrderOf(arel.Values(arel.ColumnOf(number), int64(3), int64(1))).First(ctx, db); err != nil || row.Number != 3 {
		t.Fatal(row, err)
	}
	if row, err := page.Excluding(head...).Sole(ctx, db); err != nil || row.Number != 1 {
		t.Fatal(row, err)
	}
	if row, err := q.ExcludingQuery(page).Sole(ctx, db); err != nil || row.Number != 3 {
		t.Fatal(row, err)
	}
}

func checkCollectionKeys(t *testing.T, db record.DB, q record.Collection[shipment]) {
	t.Helper()
	ctx := t.Context()
	key := func(id int64) record.Key[shipment] {
		return record.NewKey[shipment](arel.Arg("pg_catalog", "int8", id))
	}
	if empty, err := q.FindMany(ctx, db); err != nil || empty == nil || len(empty) != 0 {
		t.Fatal(empty, err)
	}
	if _, err := q.FindMany(ctx, db, record.Key[shipment]{}); err == nil {
		t.Fatal("missing key accepted")
	}
	if _, err := q.Offset(-1).FindMany(ctx, db, key(1)); err == nil {
		t.Fatal("negative key offset accepted")
	}
	if _, err := q.None().FindMany(ctx, db, key(1)); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	def := parcelDefinition()
	def.Dialect = db.Dialect()
	def.BatchKeys = nil
	parcels := record.NewTable(def)
	if _, err := parcels.FindMany(ctx, db, record.NewKey[parcel](arel.Arg("pg_catalog", "int8", int64(1)))); err == nil {
		t.Fatal("missing primary key accepted")
	}
	loaded := map[int64]string{}
	link := record.NewAssociation("Shipment.Parcel", record.RelationOf(parcels), []string{"id"},
		func(s *shipment) []arel.Argument { return []arel.Argument{arel.Arg("pg_catalog", "int8", s.Number)} },
		func(s *shipment, rows []parcel) {
			if len(rows) == 1 {
				loaded[s.Number] = rows[0].Title
			}
		})
	// If the target schema has changed, callers must not see partially loaded shipments.
	stale := link.Where(arel.Column[*parcel, string]("obsolete").Eq("old"))
	if rows, err := q.Preload(stale).FindMany(ctx, db, key(3), key(2)); err == nil || rows != nil || len(loaded) != 0 {
		t.Fatal(rows, loaded, err)
	}
	rows, err := q.Preload(link).FindMany(ctx, db, key(3), key(2), key(3))
	if err != nil || len(rows) != 2 || rows[0].Number != 3 || rows[1].Number != 2 || len(loaded) != 2 || loaded[3] != "beans" || loaded[2] != "fruit" {
		t.Fatal(rows, loaded, err)
	}
}

func checkCollectionGroups(t *testing.T, db record.DB, q record.Collection[shipment]) {
	t.Helper()
	ctx := t.Context()
	if n, err := q.GroupBy(arel.ColumnOf(note)).Count(ctx, db); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if n, err := q.Having(arel.Count[*shipment]().Gt(1)).GroupBy(arel.ColumnOf(note)).Count(ctx, db); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	distinct := q.DistinctOn(arel.ColumnOf(note))
	locked := q.Where(number.Eq(1)).ForUpdate().LockOf("shipments")
	if db.Dialect() == arel.PostgreSQL {
		if rows, err := distinct.All(ctx, db); err != nil || len(rows) != 2 {
			t.Fatal(rows, err)
		}
		if row, err := locked.Sole(ctx, db); err != nil || row.Number != 1 {
			t.Fatal(row, err)
		}
	} else {
		if _, _, err := distinct.SQL(); err == nil {
			t.Fatal("SQLite accepted DISTINCT ON")
		}
		if _, _, err := locked.SQL(); err == nil {
			t.Fatal("SQLite accepted row lock")
		}
	}
}

func checkBatchVisits(t *testing.T, db record.DB, q record.Collection[shipment]) {
	t.Helper()
	ctx := t.Context()
	opts := record.BatchOptions[shipment]{Size: 1, Order: []arel.Order[*shipment]{number.Desc()}, Start: &shipment{Number: 3}, Finish: &shipment{Number: 2}}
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
	err = q.InBatches(ctx, db, opts, func(page record.Collection[shipment]) error {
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

func checkLocks(t *testing.T, q record.Collection[shipment], pg bool) {
	t.Helper()
	for _, locked := range []record.Collection[shipment]{q.ForShare().SkipLocked(), q.ForKeyShare(), q.ForUpdate().NoWait(), q.ForNoKeyUpdate()} {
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
		full := record.ProjectRecord(pgRelation[shipment]("", d.Name), record.Columns[shipment](d.Columns...)).WithSnapshot(d.Snapshot)
		small := record.NewTable(d).Collection
		measureReads(b, pgdb.Wrap(db), full.Order(number.Asc()).All, small.Order(number.Asc()).All)
	})
	b.Run("sqlite", func(b *testing.B) {
		db := sqliteShipments(b, seed)
		full := sqliteRelation("", d.Name, d.Columns, d.Dest).WithSnapshot(d.Snapshot)
		small := sqliteTable(d).Collection
		measureReads(b, sqlite.Wrap(db), full.Order(number.Asc()).All, small.Order(number.Asc()).All)
	})
}

func measureReads(b *testing.B, db record.DB, full, compact func(context.Context, record.DB) ([]shipment, error)) {
	for _, tc := range []struct {
		read func(context.Context, record.DB) ([]shipment, error)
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
