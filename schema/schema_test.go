package schema_test

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"grail/schema"
)

func TestInspect(t *testing.T) {
	raw := os.Getenv("GRAIL_TEST_URL")
	if raw == "" {
		t.Skip("set GRAIL_TEST_URL for PostgreSQL tests")
	}
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	ns := fmt.Sprintf("store_%d", time.Now().UnixNano())
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+ns); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := conn.Exec(context.Background(), "DROP SCHEMA "+ns+" CASCADE"); err != nil {
			t.Error(err)
		}
	}()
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
 CREATE TABLE events(id int) PARTITION BY RANGE(id);
 CREATE TABLE child PARTITION OF events DEFAULT;
 CREATE TABLE empty();
 ALTER TABLE products ADD CONSTRAINT combined CHECK (region > cost) NOT VALID;
 ALTER TABLE products ADD CONSTRAINT constant CHECK (true);
 ALTER TABLE products ADD CONSTRAINT whole CHECK (region > 0 AND products.* IS NOT NULL);`)
	if err != nil {
		t.Fatal(err)
	}
	tables, err := schema.Inspect(ctx, conn, ns)
	if err != nil {
		t.Fatal(err)
	}
	if len(tables) != 4 || tables[0].Name != "empty" || tables[2].Name != "products" {
		t.Fatalf("unexpected tables: %+v", tables)
	}
	p := tables[2]
	if len(p.Columns) != 6 || p.Columns[0].Identity != "always" || p.Columns[3].Comment != "List price" {
		t.Fatalf("columns: %+v", p.Columns)
	}
	price, tags, total := p.Columns[3], p.Columns[4], p.Columns[5]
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
	if len(p.Indexes) != 2 || !p.Indexes[0].Unique || p.Indexes[0].Predicate == "" || len(p.Indexes[0].Keys) != 1 || !strings.Contains(p.Indexes[0].Keys[0], "lower") {
		t.Fatalf("constraints: %+v", p)
	}
}
