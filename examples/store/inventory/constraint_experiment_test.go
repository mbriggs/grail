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
	"grail/internal/errtree"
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

func (e *rejectedInsert[T]) Error() string { return e.issues.Error() }
func (e *rejectedInsert[T]) Unwrap() error { return e.cause }

// The issues describe the same failure as the native cause. A second
// branch is reserved for an independent error such as a failed rollback.
func (e *rejectedInsert[T]) As(target any) bool {
	issues, ok := target.(*model.Errors[T])
	if ok {
		*issues = e.issues
	}
	return ok
}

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
	var pg *pgconn.PgError
	if !errtree.Single(err) || !errors.As(err, &pg) || pg.Where != "" || pg.SchemaName != table.Schema || pg.TableName != table.Name {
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

func TestConstraintBeforeRollback(t *testing.T) {
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	for _, drop := range []bool{false, true} {
		conn, err := db.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		table := inspectedTable(t, conn.Conn(), "products")
		input := constraintPolicy[Product]{fields: params.Permit(Products.InventoryCount).Columns()}
		err = record.TransactionFunc(ctx, conn, func(tx pgx.Tx) error {
			_, err := Products.Create(ctx, tx, Products.Name.Set("Tea"), Products.InventoryCount.Set(-1))
			rejected := input.insertFailure(table, err)
			if drop {
				if err := tx.Conn().Close(ctx); err != nil {
					t.Fatal(err)
				}
			}
			return rejected
		})
		conn.Release()
		issues, ok := errors.AsType[model.Errors[Product]](err)
		if !ok || issues.Message(Products.InventoryCount) != "Stock cannot be negative." || !record.Constraint(err, record.CheckViolation, "products_inventory_count_check") {
			t.Fatal(err)
		}
		if errtree.Single(err) == drop {
			t.Fatalf("connection lost %t, wrong failure attribution: %v", drop, err)
		}
	}
}

// An AFTER trigger's nested write has server context. A BEFORE trigger can
// change the proposed row and return before PostgreSQL checks the constraint.
// Neither the rule name nor an empty Where establishes who supplied the value.
func TestConstraintRewrite(t *testing.T) {
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	conn, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	table := inspectedTable(t, conn.Conn(), "products")
	_, err = conn.Exec(ctx, `
 CREATE FUNCTION rewrite_stock() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN
   IF NEW.name = 'Rewrite' THEN NEW.inventory_count := -1; END IF;
   RETURN NEW;
 END $$;
 CREATE TRIGGER rewrite_stock BEFORE INSERT ON products
 FOR EACH ROW EXECUTE FUNCTION rewrite_stock();
 CREATE FUNCTION copy_stock() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN
   INSERT INTO products(name,inventory_count,created_at,updated_at) VALUES('Copy',-1,now(),now());
   RETURN NEW;
 END $$;
 CREATE TRIGGER copy_stock AFTER INSERT ON products
 FOR EACH ROW WHEN (NEW.name = 'Nested') EXECUTE FUNCTION copy_stock();`)
	if err != nil {
		t.Fatal(err)
	}
	type diagnostic struct{ code, schema, table, column, rule string }
	insert := func(name string, count int32) (diagnostic, error) {
		t.Helper()
		var err error
		if count < 0 {
			// Bypass input validation to obtain a real direct violation.
			_, err = Products.Create(ctx, conn, Products.Name.Set(name), Products.InventoryCount.Set(count))
		} else {
			_, err = (ProductInput{Name: name, InventoryCount: count}).Save(ctx, conn, 0)
			if _, invalid := errors.AsType[model.Errors[Product]](err); invalid {
				t.Fatal("valid input blamed for trigger failure", err)
			}
		}
		pg, ok := errors.AsType[*pgconn.PgError](err)
		if !ok || pg.Code != record.CheckViolation || pg.ConstraintName != "products_inventory_count_check" || (pg.Where != "") != (name == "Nested") {
			t.Fatal(name, err)
		}
		return diagnostic{pg.Code, pg.SchemaName, pg.TableName, pg.ColumnName, pg.ConstraintName}, err
	}
	direct, _ := insert("Direct", -1)
	rewritten, err := insert("Rewrite", 1)
	nested, nestedErr := insert("Nested", 1)
	if direct != rewritten || direct != nested {
		t.Fatal(direct, rewritten, nested)
	}
	input := constraintPolicy[Product]{fields: params.Permit(Products.Name, Products.InventoryCount).Columns()}
	if input.insertFailure(table, nestedErr) != nestedErr {
		t.Fatal("blamed the outer insert for a nested write")
	}
	// Excluding a trigger-owned column from attribution must still permit
	// the application to submit it through the generated write API.
	nameOnly := constraintPolicy[Product]{fields: params.Permit(Products.Name).Columns()}
	if nameOnly.insertFailure(table, err) != err {
		t.Fatal("blamed name for a rewritten count")
	}
	if n, err := Products.Count(ctx, conn); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
