package inventory

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"grail/internal/testdb"
	"grail/model"
	"grail/params"
	"grail/record"
	"grail/schema"
)

// Stand in for generated metadata. Only one table and the fields of this
// operation are eligible. Keep the native cause available for diagnostics.
type rejectedInsert[T any] struct {
	issues model.Errors[T]
	cause  error
}

func (e *rejectedInsert[T]) Error() string   { return e.issues.Error() }
func (e *rejectedInsert[T]) Unwrap() []error { return []error{e.issues, e.cause} }

// Optional model hook. A scaffold could supply this in an application file.
func (Product) constraintMessage(name string) string {
	if name == "products_inventory_count_check" {
		return "Stock cannot be negative."
	}
	return ""
}

type constraintPolicy[T any] struct {
	fields   []model.Attribute[T]
	messages map[string]string
}

func message[T any](input constraintPolicy[T], name, text string) constraintPolicy[T] {
	overrides := maps.Clone(input.messages)
	if overrides == nil {
		overrides = make(map[string]string)
	}
	overrides[name] = text
	input.messages = overrides
	return input
}

func (input constraintPolicy[T]) constraintMessage(name, fallback string) string {
	if name == "" {
		return fallback
	}
	if msg := input.messages[name]; msg != "" {
		return msg
	}
	if m, ok := any(*new(T)).(interface{ constraintMessage(string) string }); ok {
		if msg := m.constraintMessage(name); msg != "" {
			return msg
		}
	}
	return fallback
}

// Call only on the failure of this particular insert. A commit or a parent
// delete may report the same constraint without identifying this input.
func (input constraintPolicy[T]) insertFailure(table schema.Table, err error) error {
	fields := input.fields
	// A joined cleanup error must not become a validation response.
	var joined interface{ Unwrap() []error }
	var pg *pgconn.PgError
	if errors.As(err, &joined) || !errors.As(err, &pg) || pg.SchemaName != table.Schema || pg.TableName != table.Name {
		return err
	}
	var columns []string
	code, msg := "invalid", "Is invalid."
	switch pg.Code {
	case record.CheckViolation:
		i := slices.IndexFunc(table.Checks, func(c schema.Check) bool { return c.Name == pg.ConstraintName })
		if i < 0 {
			return err
		}
		columns = table.Checks[i].Columns
	case record.UniqueViolation:
		i := slices.IndexFunc(table.Indexes, func(idx schema.Index) bool {
			return idx.Unique && idx.Valid && !idx.Primary && !idx.Partial && idx.Name == pg.ConstraintName
		})
		if i < 0 {
			return err
		}
		columns = table.Indexes[i].Columns
		code, msg = "taken", "Has already been taken."
	case record.ForeignKeyViolation:
		i := slices.IndexFunc(table.ForeignKeys, func(fk schema.ForeignKey) bool { return fk.Name == pg.ConstraintName })
		if i < 0 {
			return err
		}
		columns = table.ForeignKeys[i].Columns
		code, msg = "missing", "Does not exist."
	case "23502":
		if !slices.ContainsFunc(table.Columns, func(c schema.Column) bool { return !c.Nullable && c.Name == pg.ColumnName }) {
			return err
		}
		columns = []string{pg.ColumnName}
		code, msg = "required", "Is required."
	default:
		return err
	}
	// A managed column failure can be a programming or deployment error.
	if len(columns) == 0 {
		return err
	}
	failure := &rejectedInsert[T]{cause: err}
	for _, name := range columns {
		i := slices.IndexFunc(fields, func(f model.Attribute[T]) bool { return f.FieldName(nil) == name })
		if i < 0 {
			return err
		}
		if len(columns) == 1 {
			failure.issues.AddCode(fields[i], code, input.constraintMessage(pg.ConstraintName, msg))
			return failure
		}
	}
	failure.issues.AddBase(code, input.constraintMessage(pg.ConstraintName, "These values are invalid together."))
	return failure
}

func inspectedTable(t *testing.T, conn *pgx.Conn, name string) schema.Table {
	t.Helper()
	tables, err := schema.Inspect(t.Context(), conn, "public")
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		if table.Name == name {
			return table
		}
	}
	t.Fatalf("missing %s", name)
	return schema.Table{}
}

func TestProductConstraintInheritance(t *testing.T) {
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	_, err := db.Exec(ctx, `
 ALTER TABLE products ADD CONSTRAINT paired CHECK (name <> 'Pair' OR inventory_count > 0) NOT VALID;
 ALTER TABLE products RENAME CONSTRAINT products_inventory_count_check TO "stock rule";
 CREATE UNIQUE INDEX product_names ON products(name);
 INSERT INTO products(name,created_at,updated_at) VALUES ('Existing',now(),now());
 CREATE SCHEMA other;
 CREATE TABLE other.products(inventory_count integer CONSTRAINT "stock rule" CHECK (inventory_count >= 0));`)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	table := inspectedTable(t, conn.Conn(), "products")
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	input := constraintPolicy[Product]{fields: params.Permit(Products.Name, Products.InventoryCount).Columns()}
	for _, tc := range []struct {
		name        string
		count       int32
		field, code string
	}{
		{"   ", 0, "name", "invalid"},
		{"Existing", 0, "name", "taken"},
		{"Tea", -1, "inventory_count", "invalid"},
		{"Pair", 0, "", "invalid"},
		{"", 0, "name", "required"},
	} {
		fields := record.Row[Product]{Products.InventoryCount.Set(tc.count)}
		if tc.name != "" {
			fields = append(fields, Products.Name.Set(tc.name))
		}
		_, err := record.Transaction(ctx, tx, func(sp pgx.Tx) (Product, error) { return Products.Create(ctx, sp, fields...) })
		if err == nil {
			t.Fatal("accepted", tc)
		}
		joined := errors.Join(err, errors.New("savepoint cleanup failed"))
		if input.insertFailure(table, joined) != joined {
			t.Fatal("masked cleanup failure")
		}
		failure := input.insertFailure(table, fmt.Errorf("create: %w", err))
		var issues model.Errors[Product]
		var pg *pgconn.PgError
		if !errors.As(failure, &issues) || issues.Len() != 1 || !errors.As(failure, &pg) || !errors.Is(failure, err) {
			t.Fatal(tc, failure)
		}
		for issue := range issues.All() {
			if issue.Field != tc.field || issue.Code != tc.code || failure.Error() != issue.String() {
				t.Fatal(tc, issue)
			}
		}
	}
	// Retry after the failed savepoints. An omitted count uses the SQL default.
	item, err := Products.Create(ctx, tx, Products.Name.Set("Tea"))
	if err != nil || item.InventoryCount != 0 {
		t.Fatal(item, err)
	}
	if n, err := Products.Count(ctx, tx); err != nil || n != 2 {
		t.Fatal(n, err)
	}

	for _, tc := range []struct{ stmt, code string }{
		{"INSERT INTO other.products VALUES(-1)", "23514"},
		{"UPDATE products SET lock_version=-1", "23514"},
		{"ALTER TABLE products ADD CONSTRAINT newer CHECK(false) NOT VALID; UPDATE products SET name='Tea'", "23514"},
		{"SELECT 1/0", "22012"},
	} {
		err := record.TransactionFunc(ctx, tx, func(sp pgx.Tx) error { _, err := sp.Exec(ctx, tc.stmt); return err })
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != tc.code || input.insertFailure(table, err) != err {
			t.Fatal("unexpected translation", tc, err)
		}
	}
}

// Import accepts both fields. The public subscription form accepts only
// email and handles an existing subscription as a successful lookup.
func TestSubscriberConstraintInheritance(t *testing.T) {
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	p, s := Products, Subscribers
	item, err := Products.Create(ctx, db, p.Name.Set("Tea"))
	if err != nil {
		t.Fatal(err)
	}
	const email = "customer@example.org"
	if err := Subscribe(ctx, db, item.ID, email); err != nil {
		t.Fatal(err)
	}
	if err := Subscribe(ctx, db, item.ID, " CUSTOMER@example.org "); err != nil {
		t.Fatal(err)
	}
	original, err := s.Sole(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, `
 INSERT INTO subscribers(product_id,email,created_at) SELECT id,'case@example.org',now() FROM products;
 -- Keep the original duplicate eligible for just its composite key.
 CREATE UNIQUE INDEX normalized_email ON subscribers(nullif(lower(email),'customer@example.org'));
`)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	table := inspectedTable(t, conn.Conn(), "subscribers")
	fields := []model.Attribute[Subscriber]{s.ProductID, s.Email}
	for _, tc := range []struct {
		product                               int64
		email, token, constraint, field, code string
	}{
		{0, "missing@example.org", "new", "subscribers_product_id_fkey", "product_id", "missing"},
		{item.ID, email, "new", "subscribers_product_id_email_key", "", "taken"},
		{item.ID, "new@example.org", original.Token, "subscribers_token_key", "", ""},
		{item.ID, "CASE@example.org", "new", "normalized_email", "", ""},
	} {
		_, err := Subscribers.Create(ctx, conn, s.ProductID.Set(tc.product), s.Email.Set(tc.email), s.Token.Set(tc.token))
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.ConstraintName != tc.constraint {
			t.Fatal(tc.constraint, err)
		}
		if (constraintPolicy[Subscriber]{fields: fields[1:]}).insertFailure(table, err) != err {
			t.Fatal("misattributed to public form", tc.constraint)
		}
		got := (constraintPolicy[Subscriber]{fields: fields}).insertFailure(table, err)
		if tc.code == "" {
			if got != err {
				t.Fatal(tc.constraint, got)
			}
			continue
		}
		var issues model.Errors[Subscriber]
		if !errors.Is(got, err) || !errors.As(got, &issues) || issues.Len() != 1 {
			t.Fatal(tc.constraint, got)
		}
		for issue := range issues.All() {
			if issue.Field != tc.field || issue.Code != tc.code {
				t.Fatal(tc.constraint, issue)
			}
		}
	}
}

// The first insert can fail at commit even though the final insert and both
// savepoints succeed. No individual changeset owns the transaction error.
func TestDeferredSubscription(t *testing.T) {
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	item, err := Products.Create(ctx, db, Products.Name.Set("Tea"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, `
 ALTER TABLE subscribers ALTER CONSTRAINT subscribers_product_id_fkey DEFERRABLE INITIALLY DEFERRED;
 ALTER TABLE subscribers ADD CONSTRAINT one_email UNIQUE(email) DEFERRABLE INITIALLY DEFERRED;`)
	if err != nil {
		t.Fatal(err)
	}
	other, err := Products.Create(ctx, db, Products.Name.Set("Coffee"))
	if err != nil {
		t.Fatal(err)
	}
	s := Subscribers
	const email = "existing@example.org"
	if _, err := Subscribers.Create(ctx, db, s.ProductID.Set(other.ID), s.Email.Set(email)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		product           int64
		email, code, name string
	}{
		{0, "missing@example.org", record.ForeignKeyViolation, "subscribers_product_id_fkey"},
		{item.ID, email, record.UniqueViolation, "one_email"},
	} {
		var committed, rolledBack [2]int
		var inserted int
		row, err := record.Transaction(ctx, db, func(tx pgx.Tx) (Subscriber, error) {
			var last Subscriber
			for i, input := range []Subscriber{{ProductID: tc.product, Email: tc.email}, {ProductID: item.ID, Email: "valid@example.org"}} {
				saved, err := record.Transaction(ctx, tx, func(sp pgx.Tx) (Subscriber, error) {
					if err := record.AfterCommit(sp, func() { committed[i]++ }); err != nil {
						return Subscriber{}, err
					}
					if err := record.AfterRollback(sp, func() { rolledBack[i]++ }); err != nil {
						return Subscriber{}, err
					}
					return Subscribers.Create(ctx, sp, s.ProductID.Set(input.ProductID), s.Email.Set(input.Email))
				})
				if err != nil {
					return Subscriber{}, err
				}
				if saved.ID != 0 {
					inserted++
				}
				last = saved
			}
			return last, nil
		})
		if !record.Constraint(err, tc.code, tc.name) || row.ID != 0 || inserted != 2 || committed != [2]int{} || rolledBack != [2]int{1, 1} {
			t.Fatal(tc.name, row.ID, inserted, committed, rolledBack, err)
		}
		if survivor, err := s.Sole(ctx, db); err != nil || survivor.ProductID != other.ID || survivor.Email != email {
			t.Fatal(survivor.ID, err)
		}
	}
}

func TestConstraintMessagePrecedence(t *testing.T) {
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	conn, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	table := inspectedTable(t, conn.Conn(), "products")
	const rule = "products_inventory_count_check"
	base := constraintPolicy[Product]{fields: params.Permit(Products.Name, Products.InventoryCount).Columns()}
	_, err = Products.Create(ctx, conn, Products.Name.Set("Tea"), Products.InventoryCount.Set(-1))
	if !record.Constraint(err, record.CheckViolation, rule) {
		t.Fatal(err)
	}
	restock := message(base, rule, "Enter zero or more units.")
	imported := message(restock, rule, "Check the quantity in this row.")
	for _, tc := range []struct {
		input constraintPolicy[Product]
		want  string
	}{
		{base, "Stock cannot be negative."},
		{restock, "Enter zero or more units."},
		{imported, "Check the quantity in this row."},
		{message(base, "products_name_check", "Wrong rule"), "Stock cannot be negative."},
	} {
		failure := tc.input.insertFailure(table, err)
		var issues model.Errors[Product]
		if !errors.Is(failure, err) || !errors.As(failure, &issues) || issues.Len() != 1 || issues.Message(Products.InventoryCount) != tc.want {
			t.Fatal(tc.want, failure)
		}
		for issue := range issues.All() {
			if issue.Code != "invalid" {
				t.Fatal(issue)
			}
		}
	}
	unrelated := message(constraintPolicy[Product]{fields: params.Permit(Products.Name).Columns()}, rule, "Wrong field")
	if unrelated.insertFailure(table, err) != err {
		t.Fatal("override widened permitted fields")
	}
}
