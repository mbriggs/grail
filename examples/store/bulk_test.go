package main

import (
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/arel"
	inv "github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestBulkSubscribers(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	records := pg.Wrap(db)
	p, s := inv.Products, inv.Subscribers
	product, err := inv.Products.Create(ctx, records, p.Name.Set("Tea"))
	check(t, err)
	_, err = db.Exec(ctx, "ALTER TABLE subscribers ADD COLUMN future text")
	check(t, err)
	input := []record.Row[inv.Subscriber]{
		{s.ProductID.Set(product.ID), s.Email.Set("a@example.org")},
		{s.Email.Set("b@example.org"), s.ProductID.Set(product.ID)},
		{s.ProductID.Set(product.ID), s.Email.Set("a@example.org")},
	}
	rows, err := inv.Subscribers.InsertAll(ctx, records, input, record.InsertOptions[inv.Subscriber]{})
	check(t, err)
	if len(rows) != 2 || rows[0].Token == "" || rows[0].Token == rows[1].Token || rows[0].CreatedAt.IsZero() || input[1][0].Name() != "email" {
		t.Fatal(rows)
	}
	input[0][1] = s.Email.Set("c@example.org")
	_, err = inv.Subscribers.InsertAll(ctx, records, input[:2], record.InsertOptions[inv.Subscriber]{Strict: true})
	if !pg.Constraint(err, pg.UniqueViolation, "subscribers_product_id_email_key") {
		t.Fatal(err)
	}
	n, err := s.Count(ctx, records)
	check(t, err)
	if n != 2 {
		t.Fatal("strict write leaked", n)
	}
	a := rows[0]
	target := record.Targets[inv.Subscriber]{s.Email, s.ProductID}
	conflict := []record.Row[inv.Subscriber]{{s.ProductID.Set(product.ID), s.Email.Set("c@example.org"), s.Token.Set(a.Token)}}
	_, err = inv.Subscribers.InsertAll(ctx, records, conflict, record.InsertOptions[inv.Subscriber]{UniqueBy: target})
	if !pg.Constraint(err, pg.UniqueViolation, "subscribers_token_key") {
		t.Fatal(err)
	}
	opts := record.UpsertOptions[inv.Subscriber]{UniqueIndex: "subscribers_product_id_email_key"}
	out, err := inv.Subscribers.UpsertAll(ctx, records, []record.Row[inv.Subscriber]{{s.ProductID.Set(product.ID), s.Email.Set(a.Email), s.Token.Set("replacement"), s.CreatedAt.Set(time.Unix(0, 0))}}, opts)
	check(t, err)
	if len(out) != 1 || out[0].ID != a.ID || out[0].Token != "replacement" || !out[0].CreatedAt.Equal(a.CreatedAt) {
		t.Fatal(out)
	}
	out, err = inv.Subscribers.UpsertAll(ctx, records, input[1:], opts)
	check(t, err)
	if len(out) != 0 {
		t.Fatal("key-only update", out)
	}
}

func TestBulkPartialIndex(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	records := pg.Wrap(db)
	_, err := db.Exec(ctx, `CREATE UNIQUE INDEX products_named ON products(name) WHERE inventory_count IS NOT NULL`)
	check(t, err)
	p := inv.Products
	opts := record.UpsertOptions[inv.Product]{UniqueBy: record.Targets[inv.Product]{p.Name}, IndexWhere: []record.Predicate[inv.Product]{p.InventoryCount.IsNotNull()}}
	old := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	initial, err := inv.Products.Create(ctx, records, p.Name.Set("Tea"), p.InventoryCount.Set(3), p.UpdatedAt.Set(old))
	check(t, err)
	write := func(n int32) inv.Product {
		rows, upsertAllErr := inv.Products.UpsertAll(ctx, records, []record.Row[inv.Product]{{p.Name.Set("Tea"), p.InventoryCount.Set(n)}}, opts)
		check(t, upsertAllErr)
		if len(rows) != 1 || rows[0].ID != initial.ID || !rows[0].CreatedAt.Equal(initial.CreatedAt) {
			t.Fatal(rows)
		}
		return rows[0]
	}
	same := write(3)
	if !same.UpdatedAt.Equal(old) || same.LockVersion != 1 {
		t.Fatal(same)
	}
	changed := write(5)
	if !changed.UpdatedAt.After(old) || changed.LockVersion != 2 || changed.InventoryCount != 5 {
		t.Fatal(changed)
	}
	if _, updateErr := inv.Products.Update(ctx, records, initial.ID, initial.LockVersion, p.Name.Set("stale")); !errors.Is(updateErr, record.ErrStale) {
		t.Fatal(updateErr)
	}
	// The batch supplies no ID. Only RETURNING identifies the existing product.
	check(t, pg.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
		rows, upsertErr := inv.Products.UpsertAll(ctx, pg.Wrap(tx), []record.Row[inv.Product]{{p.Name.Set("Tea"), p.InventoryCount.Set(8)}}, opts)
		if upsertErr != nil {
			return upsertErr
		}
		_, upsertErr = p.Touch(ctx, pg.Wrap(tx), rows[0].ID, rows[0].LockVersion, record.TouchOptions[inv.Product]{Time: &old})
		return upsertErr
	}))
	got, err := inv.Products.Find(ctx, records, changed.ID)
	check(t, err)
	if got.InventoryCount != 8 || got.LockVersion != 4 || !got.UpdatedAt.Equal(old) {
		t.Fatal(got)
	}
}

func TestBulkProjection(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	records := pg.Wrap(db)
	s := inv.Subscribers
	product, err := inv.Products.Create(ctx, records, inv.Products.Name.Set("Tea"))
	check(t, err)
	row := record.Row[inv.Subscriber]{s.ProductID.Set(product.ID), s.Email.Set("Tea@example.org")}
	ins, err := inv.Subscribers.BuildInsert([]record.Row[inv.Subscriber]{row, row}, record.InsertOptions[inv.Subscriber]{})
	check(t, err)
	type recipient struct {
		Address string
		ID      int64
	}
	got, err := pg.Scan[recipient](ctx, db, ins.Returning(arel.ColumnOf(s.ID), arel.TextColumn[*inv.Subscriber](s.Email.Name()).Lower().As("address")))
	check(t, err)
	if len(got) != 1 || got[0].ID == 0 || got[0].Address != "tea@example.org" {
		t.Fatal(got)
	}
	tag, err := pg.Exec(ctx, db, ins)
	check(t, err)
	if tag.RowsAffected() != 0 {
		t.Fatal(tag)
	}
	up, err := inv.Subscribers.BuildUpsert([]record.Row[inv.Subscriber]{append(row, s.Token.Set("fresh"))}, record.UpsertOptions[inv.Subscriber]{UniqueIndex: "subscribers_product_id_email_key"})
	check(t, err)
	tag, err = pg.Exec(ctx, db, up)
	check(t, err)
	sub, err := inv.Subscribers.Find(ctx, records, got[0].ID)
	check(t, err)
	if tag.RowsAffected() != 1 || sub.Token != "fresh" {
		t.Fatal(tag, sub)
	}
}

func TestBulkProjectionRollback(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	p := inv.Products
	stmt, err := inv.Products.BuildInsert([]record.Row[inv.Product]{{p.Name.Set("text")}}, record.InsertOptions[inv.Product]{Strict: true})
	check(t, err)
	type invalid struct{ Name int64 }
	_, err = pg.Transaction(ctx, db, func(tx pgx.Tx) ([]invalid, error) {
		return pg.Scan[invalid](ctx, tx, stmt.Returning(arel.ColumnOf(p.Name)))
	})
	var scanErr pgx.ScanArgError
	if !errors.As(err, &scanErr) {
		t.Fatal("expected decoding failure", err)
	}
	n, err := p.Count(ctx, pg.Wrap(db))
	check(t, err)
	if n != 0 {
		t.Fatal(n)
	}
}

func TestScopedSubscribers(t *testing.T) {
	t.Parallel()
	ctx, records := t.Context(), pg.Wrap(storeDB(t))
	p, s := inv.Products, inv.Subscribers
	a, err := inv.Products.Create(ctx, records, p.Name.Set("Tea"))
	check(t, err)
	b, err := inv.Products.Create(ctx, records, p.Name.Set("Coffee"))
	check(t, err)
	scope := p.Subscribers.For(&a)
	rows := []record.Row[inv.Subscriber]{
		{s.Email.Set("first@example.org"), s.ProductID.Set(b.ID)},
		{s.Email.Set("second@example.org")},
	}
	got, err := inv.Subscribers.InsertAll(ctx, records, rows, record.InsertOptions[inv.Subscriber]{CreateFrom: scope, Strict: true})
	check(t, err)
	if len(got) != 2 || got[0].ProductID != a.ID || got[1].ProductID != a.ID || rows[0][1].Value() != b.ID || len(rows[1]) != 1 {
		t.Fatal(got, rows)
	}
	changed, err := inv.Subscribers.UpsertAll(ctx, records, rows[:1], record.UpsertOptions[inv.Subscriber]{
		UniqueIndex: "subscribers_product_id_email_key",
		CreateFrom:  scope.Where(s.Token.Eq("from-where")).CreateWith(s.Token.Set("from-create-with")),
		UpdateOnly:  record.Targets[inv.Subscriber]{s.Token},
	})
	check(t, err)
	if len(changed) != 1 || changed[0].ProductID != a.ID || changed[0].Token != "from-create-with" {
		t.Fatal(changed)
	}
	// As in Rails insert_all!, later scope values can replace the owner.
	for name, source := range map[string]record.Relation[inv.Subscriber]{
		"where":    scope.Where(s.ProductID.Eq(b.ID)),
		"defaults": scope.CreateWith(s.ProductID.Set(b.ID)),
	} {
		input := []record.Row[inv.Subscriber]{{s.Email.Set(name + "@example.org"), s.ProductID.Set(a.ID)}}
		inserted, insertAllErr := s.InsertAll(ctx, records, input, record.InsertOptions[inv.Subscriber]{CreateFrom: source, Strict: true})
		check(t, insertAllErr)
		if len(inserted) != 1 || inserted[0].ProductID != b.ID {
			t.Fatal(name, inserted)
		}
	}
	n, err := scope.Count(ctx, records)
	check(t, err)
	if n != 2 {
		t.Fatal(n)
	}
}

func TestConditionalStockUpsert(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	records := pg.Wrap(db)
	_, err := db.Exec(ctx, "CREATE UNIQUE INDEX products_named ON products(name) WHERE inventory_count IS NOT NULL")
	check(t, err)
	p := inv.Products
	old := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	tea, err := inv.Products.Create(ctx, records, p.Name.Set("Tea"), p.InventoryCount.Set(3), p.UpdatedAt.Set(old))
	check(t, err)
	count := arel.NumberOf(p.InventoryCount)
	opts := record.UpsertOptions[inv.Product]{
		UniqueBy: record.Targets[inv.Product]{p.Name}, IndexWhere: []record.Predicate[inv.Product]{p.InventoryCount.IsNotNull()},
		UpdateSet:   record.Row[inv.Product]{count.SetExpr(count.AddExpr(count.Excluded()))},
		UpdateWhere: []record.Predicate[inv.Product]{p.LockVersion.Eq(0), count.Excluded().Gt(0)},
	}
	input := []record.Row[inv.Product]{{p.Name.Set("Tea"), p.InventoryCount.Set(4)}}
	rows, err := inv.Products.UpsertAll(ctx, records, input, opts)
	check(t, err)
	if len(rows) != 1 || rows[0].ID != tea.ID || rows[0].InventoryCount != 7 || !rows[0].UpdatedAt.Equal(old) || rows[0].LockVersion != 1 {
		t.Fatal(rows)
	}
	// The stale update is skipped. The guard does not apply to new rows.
	rows, err = inv.Products.UpsertAll(ctx, records, append(input, record.Row[inv.Product]{p.Name.Set("Mug"), p.InventoryCount.Set(0)}), opts)
	check(t, err)
	if len(rows) != 1 || rows[0].Name != "Mug" || rows[0].LockVersion != 0 || rows[0].UpdatedAt.IsZero() {
		t.Fatal(rows)
	}
	after, err := inv.Products.Find(ctx, records, tea.ID)
	check(t, err)
	if after.InventoryCount != 7 || after.LockVersion != 1 || !after.UpdatedAt.Equal(old) {
		t.Fatal(after)
	}
}

func TestKeyOnlyConflictAssignment(t *testing.T) {
	t.Parallel()
	ctx, records := t.Context(), pg.Wrap(storeDB(t))
	s := inv.Subscribers
	p, err := inv.Products.Create(ctx, records, inv.Products.Name.Set("Tea"))
	check(t, err)
	input := []record.Row[inv.Subscriber]{{s.ProductID.Set(p.ID), s.Email.Set("joe@example.org")}}
	opts := record.UpsertOptions[inv.Subscriber]{UniqueIndex: "subscribers_product_id_email_key", UpdateSet: record.Row[inv.Subscriber]{s.Token.Set("replaced")}}
	first, err := inv.Subscribers.UpsertAll(ctx, records, input, opts)
	check(t, err)
	second, err := inv.Subscribers.UpsertAll(ctx, records, input, opts)
	check(t, err)
	if len(first) != 1 || len(second) != 1 || first[0].Token == "replaced" || second[0].Token != "replaced" || first[0].ID != second[0].ID {
		t.Fatal(first, second)
	}
}

func TestTouchImportedSubscriptions(t *testing.T) {
	t.Parallel()
	ctx, records := t.Context(), pg.Wrap(storeDB(t))
	s := inv.Subscribers
	product, err := inv.Products.Create(ctx, records, inv.Products.Name.Set("Tea"))
	check(t, err)
	sub, err := inv.Subscribers.Create(ctx, records, s.ProductID.Set(product.ID), s.Email.Set("tea@example.org"))
	check(t, err)
	stamp := time.Date(2019, 8, 1, 12, 0, 0, 0, time.UTC)
	opts := record.TouchOptions[inv.Subscriber]{Time: &stamp, Columns: record.Timestamps[inv.Subscriber]{s.CreatedAt}}
	rows, err := inv.Subscribers.TouchWhere(ctx, records, s.Where(s.ProductID.Eq(product.ID)), opts)
	check(t, err)
	if len(rows) != 1 || !rows[0].CreatedAt.Equal(stamp) || rows[0].Token != sub.Token {
		t.Fatal(rows)
	}
}

func TestLargeScopedUpsertKeepsStatementBoundary(t *testing.T) {
	t.Parallel()
	ctx, records := t.Context(), pg.Wrap(storeDB(t))
	p, s := inv.Products, inv.Subscribers
	product, err := p.Create(ctx, records, p.Name.Set("Tea"))
	check(t, err)
	// Repeating the product ID as a separate bind per row would exceed
	// 65535. The first and last rows must still collide in one statement.
	rows := make([]record.Row[inv.Subscriber], 32768)
	for i := range rows {
		rows[i] = record.Row[inv.Subscriber]{s.Email.Set(strconv.Itoa(i) + "@example.org")}
	}
	rows[len(rows)-1] = rows[0]
	_, err = s.UpsertAll(ctx, records, rows, record.UpsertOptions[inv.Subscriber]{
		CreateFrom:  p.Subscribers.For(&product),
		UniqueIndex: "subscribers_product_id_email_key",
		UpdateSet:   record.Row[inv.Subscriber]{s.Token.Set("changed")},
	})
	var violation *pgconn.PgError
	if !errors.As(err, &violation) || violation.Code != "21000" {
		t.Fatalf("expected cardinality violation, got %v", err)
	}
	n, err := s.Count(ctx, records)
	check(t, err)
	if n != 0 {
		t.Fatalf("failed upsert left %d rows", n)
	}
}
