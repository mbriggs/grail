package schema_test

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/schema"
	schemapg "github.com/mbriggs/grail/schema/pg"
)

func TestInspect(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t)
	ctx := t.Context()
	acquired, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer acquired.Release()
	conn := acquired.Conn()
	const ns = "store_test"
	if _, execErr := conn.Exec(ctx, "CREATE SCHEMA "+ns); execErr != nil {
		t.Fatal(execErr)
	}
	_, err = conn.Exec(ctx, "SET search_path="+ns+`;
 CREATE TYPE state AS ENUM ('draft','live');
 CREATE DOMAIN price AS numeric(10,2) DEFAULT 0 NOT NULL;
 CREATE TABLE shops(code text, region int, PRIMARY KEY(region,code));
 CREATE TABLE products(
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 code text, obsolete int, region int, cost price, tags state[],
 total numeric GENERATED ALWAYS AS (cost*2) STORED,
 CONSTRAINT positive CHECK(cost>=0),
 FOREIGN KEY(region,code) REFERENCES shops(region,code) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED);
 ALTER TABLE products DROP COLUMN obsolete;
 COMMENT ON COLUMN products.cost IS 'List price';
 CREATE UNIQUE INDEX active ON products(lower(code)) INCLUDE(region) WHERE cost>0;
 CREATE INDEX prefix ON products(region, lower(code) text_pattern_ops);
 CREATE TABLE events(id int) PARTITION BY RANGE(id);
 CREATE TABLE child PARTITION OF events DEFAULT;
 CREATE TABLE empty();
 ALTER TABLE products ADD CONSTRAINT combined CHECK (region > cost) NOT VALID;
 ALTER TABLE products ADD CONSTRAINT constant CHECK (true);
 ALTER TABLE products ADD CONSTRAINT whole CHECK (region > 0 AND products.* IS NOT NULL);`)
	if err != nil {
		t.Fatal(err)
	}
	tables, err := schemapg.Inspect(ctx, conn, ns)
	if err != nil {
		t.Fatal(err)
	}
	if len(tables) != 4 || tables[0].Name != "empty" || tables[2].Name != "products" {
		t.Fatalf("unexpected tables: %+v", tables)
	}
	p := tables[2]
	// Old rows can hold NULL until the constraint is validated.
	for _, step := range []struct {
		sql      string
		nullable bool
	}{{"ALTER TABLE products ADD CONSTRAINT coded NOT NULL code NOT VALID", true}, {"ALTER TABLE products VALIDATE CONSTRAINT coded", false}, {"ALTER TABLE products ALTER code DROP NOT NULL", true}} {
		if _, err := conn.Exec(ctx, step.sql); err != nil {
			t.Fatal(err)
		}
		again, err := schemapg.Inspect(ctx, conn, ns)
		if err != nil {
			t.Fatal(err)
		}
		if got := again[2].Columns[1]; got.Name != "code" || got.Nullable != step.nullable {
			t.Errorf("%s: %+v", step.sql, got)
		}
	}
	if len(p.Columns) != 6 || p.Columns[0].Identity != "always" || p.Columns[3].Comment != "List price" {
		t.Fatalf("columns: %+v", p.Columns)
	}
	price, tags, total := p.Columns[3], p.Columns[4], p.Columns[5]
	if price.SQLType != "store_test.price" || price.DomainBase != "numeric(10,2)" || tags.DomainBase != "" {
		t.Fatal(price, tags)
	}
	if price.Nullable || price.Type != "numeric" || price.Default == "" || !tags.Array || !tags.Nullable || !slices.Equal(tags.EnumValues, []string{"draft", "live"}) || total.Default != "" || total.Generated != "stored" || total.Expression == "" {
		t.Fatalf("types: %+v", p.Columns)
	}
	if !slices.Equal(tables[3].PrimaryKey, []string{"region", "code"}) || len(p.ForeignKeys) != 1 {
		t.Fatalf("keys: %+v", tables)
	}
	k := p.ForeignKeys[0]
	if !slices.Equal(k.Columns, []string{"region", "code"}) || !slices.Equal(k.ReferencedColumns, []string{"region", "code"}) || k.ReferencedTable != "shops" || k.OnDelete != "CASCADE" || !k.InitiallyDeferred {
		t.Fatalf("foreign key: %+v", k)
	}
	if len(p.Checks) != 4 {
		t.Fatal(p.Checks)
	}
	for i, want := range [][]string{{"region", "cost"}, nil, {"cost"}, {"region", ""}} {
		if check := p.Checks[i]; !slices.Equal(check.Columns, want) || check.Validated != (i != 0) {
			t.Fatalf("check %d: %+v", i, check)
		}
	}
	if len(p.Indexes) != 3 || !p.Indexes[0].Unique || p.Indexes[0].Predicate == "" || len(p.Indexes[0].Keys) != 1 || !strings.Contains(p.Indexes[0].Keys[0], "lower") {
		t.Fatalf("constraints: %+v", p)
	}

	if idx := p.Indexes[0]; idx.NonstandardOrder || idx.NonstandardEquality {
		t.Fatalf("default expression key: %+v", idx)
	}
	if idx := p.Indexes[1]; idx.Name != "prefix" || !idx.NonstandardOrder || !idx.NonstandardEquality {
		t.Fatalf("non-default expression opclass: %+v", idx)
	}

	// The initial SET LOCAL batch has no bind arguments. Exercise the
	// parameterized catalog reads too, including their array codecs.
	for _, mode := range []pgx.QueryExecMode{
		pgx.QueryExecModeCacheStatement, pgx.QueryExecModeCacheDescribe,
		pgx.QueryExecModeDescribeExec, pgx.QueryExecModeExec, pgx.QueryExecModeSimpleProtocol,
	} {
		t.Run(mode.String(), func(t *testing.T) {
			modeCtx := t.Context()
			cfg := conn.Config()
			cfg.DefaultQueryExecMode = mode
			c, err := pgx.ConnectConfig(modeCtx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer testcases.CloseContext(t, c)
			got, err := schemapg.Inspect(modeCtx, c, ns)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tables) {
				t.Fatalf("catalog differs from default connection: %+v", got)
			}
		})
	}
}

func postgresInspection(t *testing.T) {

	db := testdb.Postgres(t)
	if _, err := db.Exec(t.Context(), "CREATE TABLE widgets(id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	checkInspection(t, func(ctx context.Context) ([]schema.Table, error) {
		//nolint:contextcheck // The pool must supply a live connection before Inspect receives the cancelled context.
		conn, err := db.Acquire(t.Context())
		if err != nil {
			return nil, err
		}
		defer conn.Release()
		return schemapg.Inspect(ctx, conn.Conn(), "public")
	})
}
