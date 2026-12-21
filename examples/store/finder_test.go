package main

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/arel"
	inv "github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/internal/sqlcore"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

type finderProbe struct {
	pg.DB
	query string
	args  []any
	calls int
}

func (p *finderProbe) Query(ctx context.Context, query string, args ...any) (pgx.Rows, error) {
	p.calls++
	p.query, p.args = query, args
	return p.DB.Query(ctx, query, args...)
}

// Both ID and LockVersion are int64. A positional scan using the generated
// column order can silently exchange the identity and optimistic lock.
func TestReorderedProductProjection(t *testing.T) {
	t.Parallel()
	ctx, records := t.Context(), pg.Wrap(storeDB(t))
	p := inv.Products
	created, err := p.Create(ctx, records, p.Name.Set("Tea"))
	check(t, err)
	if created.ID == created.LockVersion {
		t.Fatal("fixture needs distinct key and version")
	}
	q := record.ProjectRecord(record.RelationOf(p.Collection).Where(p.ID.Eq(created.ID)), record.Columns[inv.Product](
		"lock_version", "name", "inventory_count", "created_at", "updated_at", "id"))
	row, err := q.Sole(ctx, records)
	check(t, err)
	if row.ID != created.ID || row.LockVersion != created.LockVersion {
		t.Fatalf("got key/version %d/%d, want %d/%d", row.ID, row.LockVersion, created.ID, created.LockVersion)
	}
	row.Name = "Coffee"
	saved, err := p.Save(ctx, records, *row)
	check(t, err)
	if saved.ID != created.ID || saved.LockVersion != created.LockVersion+1 || saved.Name != row.Name {
		t.Fatal(saved)
	}
}

func TestProductFinders(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	records := pg.Wrap(db)
	p, s := inv.Products, inv.Subscribers
	rel := record.RelationOf(p.Collection)
	for i, name := range []string{"C", "B", "A", "B", "C"} {
		product, err := inv.Products.Create(ctx, records, p.Name.Set(name), p.InventoryCount.Set(int32(i)))
		check(t, err)
		_, err = inv.Subscribers.Create(ctx, records, s.ProductID.Set(product.ID), s.Email.Set("reader@example.org"))
		check(t, err)
	}
	probe := &finderProbe{DB: db}
	measured := pg.Wrap(probe)
	first, err := p.First(ctx, measured)
	check(t, err)
	if first.ID != 1 || !strings.Contains(probe.query, `ORDER BY "products"."id" ASC`) {
		t.Fatal(first, probe.query)
	}
	_, err = p.Take(ctx, measured)
	check(t, err)
	if strings.Contains(probe.query, "ORDER BY") {
		t.Fatal(probe.query)
	}
	if _, soleErr := p.Sole(ctx, measured); !errors.Is(soleErr, record.ErrTooManyRows) || len(probe.args) != 1 || probe.args[0] != 2 {
		t.Fatal(soleErr, probe.query, probe.args)
	}
	limited, err := p.Order(p.ID.Desc()).Limit(1).Sole(ctx, measured)
	check(t, err)
	if limited.ID != 5 || probe.args[0] != 1 {
		t.Fatal(limited, probe.args)
	}
	if _, soleErr := p.Limit(0).Sole(ctx, records); !errors.Is(soleErr, sql.ErrNoRows) {
		t.Fatal(soleErr)
	}
	if _, soleErr := p.Where(p.Name.Eq("C")).Sole(ctx, records); !errors.Is(soleErr, record.ErrTooManyRows) {
		t.Fatal(soleErr)
	}
	if _, soleErr := p.Where(p.Name.Eq("none")).Sole(ctx, records); !errors.Is(soleErr, sql.ErrNoRows) {
		t.Fatal(soleErr)
	}
	only, err := rel.Where(p.Name.Eq("A")).Preload(p.Subscribers).Sole(ctx, records)
	check(t, err)
	if len(only.Subscribers) != 1 || only.Subscribers[0].Product != only {
		t.Fatal(only)
	}
	page := rel.Order(p.Name.Asc(), p.ID.Desc()).Offset(1).Limit(3)
	probe.calls = 0
	firstPage, err := page.Preload(p.Subscribers).Take(ctx, measured)
	check(t, err)
	if firstPage.ID != 4 || len(firstPage.Subscribers) != 1 || firstPage.Subscribers[0].Product != firstPage || probe.calls != 2 {
		t.Fatal(firstPage, probe.calls)
	}
	probe.calls = 0
	if _, findErr := page.Limit(0).Preload(p.Subscribers).First(ctx, measured); !errors.Is(findErr, sql.ErrNoRows) || probe.calls != 0 {
		t.Fatal(findErr, probe.calls)
	}
	// B4, B2, C5. Do not extend this page to include C1.
	for i, want := range map[int]int64{0: 4, 1: 2, 2: 5, -1: 5, -2: 2, -3: 4} {
		row, nthErr := page.Nth(ctx, records, i)
		if nthErr != nil || row.ID != want {
			t.Fatal(i, row, nthErr)
		}
	}
	for _, i := range []int{-4, 3} {
		if _, nthErr := page.Nth(ctx, records, i); !errors.Is(nthErr, sql.ErrNoRows) {
			t.Fatal(i, nthErr)
		}
	}
	head, err := page.FirstN(ctx, records, 9)
	check(t, err)
	if len(head) != 3 || head[0].ID != 4 || head[2].ID != 5 {
		t.Fatal(head)
	}
	tail, err := rel.Preload(p.Subscribers).LastN(ctx, records, 2)
	check(t, err)
	if len(tail) != 2 || tail[0].ID != 4 || tail[1].ID != 5 {
		t.Fatal(tail)
	}
	for i := range tail {
		if len(tail[i].Subscribers) != 1 || tail[i].Subscribers[0].Product != &tail[i] {
			t.Fatal(tail)
		}
	}
	if _, firstErr := rel.DistinctOn(arel.ColumnOf(p.Name)).First(ctx, records); firstErr != nil {
		t.Fatal(firstErr)
	}
	if _, lastErr := rel.DistinctOn(arel.ColumnOf(p.Name)).Last(ctx, records); lastErr == nil {
		t.Fatal("ambiguous DISTINCT ON order")
	}
	// Reversing this ORDER BY before DISTINCT ON would pick C1.
	last, err := rel.DistinctOn(arel.ColumnOf(p.Name)).Order(p.Name.Asc(), p.ID.Desc()).Last(ctx, measured)
	check(t, err)
	if last.ID != 5 || !strings.Contains(probe.query, "FROM (SELECT DISTINCT ON") || len(probe.args) != 1 || probe.args[0] != 1 {
		t.Fatal(last, probe.query, probe.args)
	}
}

func TestProductMembership(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	records := pg.Wrap(db)
	p := inv.Products
	rel := record.RelationOf(p.Collection)
	first, err := inv.Products.Create(ctx, records, p.Name.Set("Book"), p.InventoryCount.Set(3))
	check(t, err)
	second, err := inv.Products.Create(ctx, records, p.Name.Set("Book"), p.InventoryCount.Set(9))
	check(t, err)
	probe := &finderProbe{DB: db}
	measured := pg.Wrap(probe)
	latest := rel.DistinctOn(arel.ColumnOf(p.Name)).Order(p.Name.Asc(), p.ID.Desc()).Preload(p.Subscribers)
	if ok, err := latest.Contains(ctx, measured, first); err != nil || ok {
		t.Fatal(ok, err, probe.query)
	}
	if ok, err := latest.Contains(ctx, measured, second); err != nil || !ok || !strings.HasPrefix(probe.query, "SELECT EXISTS (") {
		t.Fatal(ok, err, probe.query)
	}
	if ok, err := rel.Where(p.InventoryCount.Gt(5)).Contains(ctx, measured, first); err != nil || ok || strings.Contains(probe.query, "FROM (SELECT") {
		t.Fatal(ok, err, probe.query)
	}
}

func TestFindManyProducts(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	records := pg.Wrap(db)
	p := inv.Products
	rel := record.RelationOf(p.Collection)
	for _, name := range []string{"Pen", "Cup", "Book"} {
		_, err := inv.Products.Create(ctx, records, p.Name.Set(name), p.InventoryCount.Set(1))
		check(t, err)
	}
	a, b, c := inv.Products.Key(3), inv.Products.Key(1), inv.Products.Key(2)
	// Both the base and an existing join occupy names used by the key lookup.
	copies := rel.As("_grail_keys_").Limit(1)
	joined := rel.As("_grail_keys").Join(arel.JoinOn[*inv.Product](copies))
	rows, err := joined.Preload(p.Subscribers).FindMany(ctx, records, a, b, c, a)
	if err != nil || len(rows) != 3 || rows[0].ID != 3 || rows[1].ID != 1 || rows[2].ID != 2 || rows[0].Subscribers == nil {
		t.Fatal(rows, err)
	}
	if filtered, findErr := rel.Where(p.ID.Gt(1)).FindMany(ctx, records, a, b); !errors.Is(findErr, sql.ErrNoRows) || filtered != nil {
		t.Fatal(filtered, findErr)
	}
	// Two rows for a must not conceal that b is absent, even when the
	// number of returned rows equals the number of input keys.
	expanded := rel.Where(p.ID.Eq(3)).Join(arel.JoinOn[*inv.Product](rel.As("copies").Limit(2)))
	for _, scope := range []record.Relation[inv.Product]{expanded, expanded.Order(p.ID.Asc())} {
		probe := &finderProbe{DB: db}
		duplicates, findErr := scope.Preload(p.Subscribers).FindMany(ctx, pg.Wrap(probe), a, b)
		if !errors.Is(findErr, record.ErrTooManyRows) || duplicates != nil || probe.calls != 1 {
			t.Fatal(duplicates, findErr, probe.calls)
		}
	}
	if distinct, findErr := expanded.Distinct().FindMany(ctx, records, a); findErr != nil || len(distinct) != 1 || distinct[0].ID != 3 {
		t.Fatal(distinct, findErr)
	}
	rows, err = rel.Order(p.Name.Asc()).Offset(1).Limit(1).FindMany(ctx, records, a, b, c)
	if err != nil || len(rows) != 1 || rows[0].Name != "Cup" {
		t.Fatal(rows, err)
	}
}

func TestGroupedProducts(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	records := pg.Wrap(db)
	p, s := inv.Products, inv.Subscribers
	rel := record.RelationOf(p.Collection)
	var products []inv.Product
	for i, name := range []string{"one", "two", "three"} {
		item, err := inv.Products.Create(ctx, records, p.Name.Set(name), p.InventoryCount.Set(1))
		check(t, err)
		products = append(products, item)
		for _, email := range []string{"one@example.org", "two@example.org", "three@example.org"}[:i+1] {
			_, err = inv.Subscribers.Create(ctx, records, s.ProductID.Set(item.ID), s.Email.Set(email))
			check(t, err)
		}
	}
	// Counting a distinct page must not project the sort key from the join.
	joined := rel.Join(p.Subscribers.Join("subscribers")).Order(sqlcore.OrderFrom[*inv.Product]("subscribers", s.ID.Desc()))
	for _, distinct := range []bool{false, true} {
		scope, size := joined, 6
		if distinct {
			scope, size = scope.Distinct(), 3
		}
		for offset := 0; offset <= 7; offset++ {
			for limit := 0; limit <= 7; limit++ {
				q := scope.Offset(offset).Limit(limit)
				want := min(max(size-offset, 0), limit)
				n, err := q.Count(ctx, records)
				check(t, err)
				one, err := q.One(ctx, records)
				check(t, err)
				many, err := q.Many(ctx, records)
				check(t, err)
				exists, err := q.Exists(ctx, records)
				check(t, err)
				if int(n) != want || one != (want == 1) || many != (want > 1) || exists != (want > 0) {
					t.Fatalf("distinct=%t offset=%d limit=%d want %d, got %d %t %t %t", distinct, offset, limit, want, n, one, many, exists)
				}
			}
		}
	}
	grouped := rel.Join(p.Subscribers.Join("subscribers")).GroupBy(arel.ColumnOf(p.ID)).Having(arel.Count[*inv.Product]().Gt(1))
	n, err := grouped.Count(ctx, records)
	check(t, err)
	if n != 2 {
		t.Fatal(n)
	}
	rows, err := grouped.Preload(p.Subscribers).FindMany(ctx, records, inv.Products.Key(products[2].ID), inv.Products.Key(products[1].ID))
	check(t, err)
	if len(rows) != 2 || rows[0].Name != "three" || len(rows[0].Subscribers) != 3 || rows[0].Subscribers[0].Product != &rows[0] || rows[1].Name != "two" {
		t.Fatal(rows)
	}
	page := grouped.Order(p.ID.Asc()).Limit(1)
	for i, item := range products {
		ok, containsErr := page.Contains(ctx, records, item)
		check(t, containsErr)
		if ok != (i == 1) {
			t.Fatal(i, ok)
		}
	}

	n, err = page.UpdateAll(ctx, records, p.InventoryCount.Set(10))
	check(t, err)
	all, err := p.Order(p.ID.Asc()).All(ctx, records)
	check(t, err)
	if n != 1 || len(all) != 3 || all[0].InventoryCount != 1 || all[1].InventoryCount != 10 || all[2].InventoryCount != 1 {
		t.Fatal(n, all)
	}

	probe := &finderProbe{DB: db}
	measured := pg.Wrap(probe)
	rows, err = p.UpdateCountersWhere(ctx, measured, page, record.Add(p.InventoryCount, 2))
	check(t, err)
	if len(rows) != 1 || rows[0].ID != products[1].ID || rows[0].LockVersion != 1 || rows[0].InventoryCount != 12 {
		t.Fatal(rows)
	}
	stamp := time.Unix(1700000000, 0).UTC()
	rows, err = p.TouchWhere(ctx, measured, page.Offset(1), record.TouchOptions[inv.Product]{Time: &stamp})
	check(t, err)
	if probe.calls != 2 || len(rows) != 1 || rows[0].ID != products[2].ID || rows[0].LockVersion != 1 || !rows[0].UpdatedAt.Equal(stamp) {
		t.Fatal(probe.calls, rows)
	}

}

func BenchmarkProductFinder(b *testing.B) {
	ctx, pool := b.Context(), testdb.Postgres(b, os.DirFS("db/migrate"))
	p, s := inv.Products, inv.Subscribers
	product, err := inv.Products.Create(ctx, pg.Wrap(pool), p.Name.Set("Tea"))
	if err != nil {
		b.Fatal(err)
	}
	if _, err := inv.Subscribers.Create(ctx, pg.Wrap(pool), s.ProductID.Set(product.ID), s.Email.Set("buyer@example.org")); err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct {
		name        string
		subscribers int
	}{{"plain", 0}, {"preload", 1}} {
		b.Run(tc.name, func(b *testing.B) {
			db := &finderProbe{DB: pool}
			q := record.RelationOf(p.Collection).Where(p.ID.Eq(product.ID))
			if tc.subscribers > 0 {
				q = q.Preload(p.Subscribers)
			}
			b.ReportAllocs()
			for b.Loop() {
				row, err := q.First(ctx, pg.Wrap(db))
				if err != nil || row.ID != product.ID || len(row.Subscribers) != tc.subscribers {
					b.Fatal(row, err)
				}
			}
			if db.calls != b.N*(1+tc.subscribers) {
				b.Fatalf("%d queries for %d reads", db.calls, b.N)
			}
		})
	}
}

// As in Active Record's test_last_on_relation_with_limit_and_offset,
// compare against slicing the original page, including a short last page.
func TestProductPageTails(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	records := pg.Wrap(db)
	_, err := db.Exec(ctx, `INSERT INTO products(name, inventory_count, created_at, updated_at)
 SELECT (n%2)::text,n,now(),now() FROM generate_series(1,5) n;
 INSERT INTO subscribers(product_id,email,created_at)
 SELECT id,'test@example.org',now() FROM products`)
	check(t, err)
	p := inv.Products
	rel := record.RelationOf(p.Collection)
	probe := &finderProbe{DB: db}
	ordered := rel.Order(p.ID.Asc())
	for _, q := range []record.Relation[inv.Product]{
		ordered.Offset(1), ordered.Limit(3), ordered.Offset(2).Limit(2), ordered.Offset(4).Limit(3), ordered.Offset(6),
		rel.As("stock").Order(p.Name.Asc(), p.ID.Desc()).Offset(1).Limit(3),
	} {
		all, err := q.All(ctx, records)
		check(t, err)
		for n := 1; n <= 5; n++ {
			tail, err := q.Preload(p.Subscribers).LastN(ctx, records, n)
			check(t, err)
			want := all[max(0, len(all)-n):]
			if len(tail) != len(want) {
				t.Fatal(n, tail, want)
			}
			for i := range tail {
				if tail[i].ID != want[i].ID || len(tail[i].Subscribers) != 1 || tail[i].Subscribers[0].Product != &tail[i] {
					t.Fatal(n, i, tail, want)
				}
			}
			probe.calls = 0
			row, err := q.Nth(ctx, pg.Wrap(probe), -n)
			if probe.calls != 1 || !strings.Contains(probe.query, "FROM (SELECT") {
				t.Fatal(probe.calls, probe.query)
			}
			if n > len(all) {
				if !errors.Is(err, sql.ErrNoRows) {
					t.Fatal(n, err)
				}
			} else if err != nil || row.ID != all[len(all)-n].ID {
				t.Fatal(n, row, all, err)
			}
		}
	}
}

func BenchmarkProductPageTail(b *testing.B) {
	ctx, db := b.Context(), testdb.Postgres(b, os.DirFS("db/migrate"))
	_, err := db.Exec(ctx, `INSERT INTO products(name, inventory_count, created_at, updated_at)
 SELECT 'Tea', n, now(), now() FROM generate_series(1,10000) n`)
	if err != nil {
		b.Fatal(err)
	}
	q := inv.Products.Offset(10)
	b.ReportAllocs()
	for b.Loop() {
		row, err := q.Last(ctx, pg.Wrap(db))
		if err != nil || row.InventoryCount != 10000 {
			b.Fatal(row, err)
		}
	}
}

// PostgreSQL locks rows skipped by OFFSET too. Returning only the suffix
// must preserve the original page's lock set, even when a peer holds a row.
func TestLockedProductPageTail(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, os.DirFS("db/migrate"))
	ctx := t.Context()
	_, err := db.Exec(ctx, `INSERT INTO products(name,inventory_count,created_at,updated_at)
 SELECT name,1,now(),now() FROM unnest(ARRAY['B','a','A','b','c','C','d']) AS name`)
	check(t, err)
	peer, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, peer)
	_, err = peer.Exec(ctx, "SELECT id FROM products WHERE id=4 FOR UPDATE")
	check(t, err)
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	_, err = tx.Exec(ctx, "SET LOCAL statement_timeout='3s'")
	check(t, err)
	// Lowercase order breaks ties by descending ID: 3,2,4,1,6,5,7.
	// Skip busy 4, offset past 3, then take the tail of [2,1,6].
	p := inv.Products
	page := record.RelationOf(p.Collection).Order(arel.TextColumn[*inv.Product](p.Name.Name()).Lower().Asc(), p.ID.Desc()).Offset(1).Limit(3).ForUpdate().SkipLocked()
	tail, err := page.LastN(ctx, pg.Wrap(tx), 2)
	check(t, err)
	if len(tail) != 2 || tail[0].ID != 1 || tail[1].ID != 6 {
		t.Fatal(tail)
	}
	rows, err := peer.Query(ctx, "SELECT id FROM products ORDER BY id FOR UPDATE SKIP LOCKED")
	check(t, err)
	free, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	check(t, err)
	// The peer can still select its own row and everything after the page.
	if !slices.Equal(free, []int64{4, 5, 7}) {
		t.Fatal(free)
	}
}

// A native selector can choose editable rows without taking over the
// projection. The same query through Scan has no revision, even when
// the destination has every column.
func TestNativeProductRevision(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	records := pg.Wrap(db)
	p := inv.Products
	const name = "Sam's tea"
	created, err := p.Create(ctx, records, p.Name.Set(name), p.InventoryCount.Set(4))
	check(t, err)
	_, err = p.Create(ctx, records, p.Name.Set("Coffee"))
	check(t, err)
	const selection = `["Sam's tea","Sam's tea"]`
	match := arel.Raw[*inv.Product, bool]([]string{"name IN (SELECT jsonb_array_elements_text(", "::jsonb))"}, selection)
	q := record.RelationOf(p.Collection).Where(match.Eq(true))
	probe := &finderProbe{DB: db}
	measured := pg.Wrap(probe)
	custom, err := pg.Scan[inv.Product](ctx, probe, q.Query())
	check(t, err)
	if len(custom) != 1 || custom[0].ID != created.ID || strings.Contains(probe.query, selection) {
		t.Fatal(custom, probe.query)
	}
	if _, ok := p.Original(custom[0]); ok {
		t.Fatal("custom scan captured a revision")
	}
	custom[0].InventoryCount++
	if _, saveErr := p.Save(ctx, measured, custom[0]); saveErr == nil || probe.calls != 1 {
		t.Fatal("custom row reached the database", probe.calls, saveErr)
	}
	row, err := q.Sole(ctx, measured)
	check(t, err)
	original, ok := p.Original(*row)
	if !ok || original.Name != name || original.InventoryCount != 4 || probe.calls != 2 {
		t.Fatal(original, ok, probe.calls)
	}
	row.InventoryCount++
	saved, err := p.Save(ctx, measured, *row)
	check(t, err)
	if saved.ID != created.ID || saved.InventoryCount != 5 || saved.LockVersion != 1 || probe.calls != 3 {
		t.Fatal(saved, probe.calls)
	}
	row.LockVersion = saved.LockVersion
	if _, err := p.Save(ctx, measured, *row); !errors.Is(err, record.ErrStale) {
		t.Fatal("lost original version", err)
	}
}
