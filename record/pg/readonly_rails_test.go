package pg_test

import (
	"errors"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	pgdb "github.com/mbriggs/grail/record/pg"
)

// A PostgreSQL read-only transaction must cover writes that bypass
// Active Record's instance guard. Use a permanent table since PostgreSQL
// allows writes to temporary tables in a read-only transaction.
func TestRailsReadOnly(t *testing.T) {
	db, out := railsComparison(t, `
class Product < ActiveRecord::Base; end
conn = Product.connection
conn.execute("CREATE TABLE products(id bigint PRIMARY KEY, name text)")
conn.execute("INSERT INTO products VALUES (1,'Tea')")
scope = Product.readonly.where(id: 1)
item = scope.first!
item.name = "Coffee"
[:save!, :destroy!].each do |action|
  begin
    item.public_send(action)
    raise "accepted #{action}"
  rescue ActiveRecord::ReadOnlyRecord
  end
end
raise unless Product.find(1).name == "Tea"
raise unless scope.update_all(name: "Coffee") == 1
begin
  Product.transaction do
    conn.execute("SET TRANSACTION READ ONLY")
    scope.update_all(name: "Juice")
    raise "accepted bulk write"
  end
rescue ActiveRecord::StatementInvalid => error
  print error.cause.result.error_field(PG::Result::PG_DIAG_SQLSTATE)
end
`)
	if os.Getenv("GRAIL_RAILS_ROOT") == "" {
		if _, err := db.Exec(t.Context(), `CREATE TABLE products(id bigint PRIMARY KEY, name text); INSERT INTO products VALUES (1,'Coffee')`); err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	_, err := pgdb.TransactionTx(ctx, db, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) (int64, error) {
		tag, err := tx.Exec(ctx, "UPDATE products SET name='Juice' WHERE id=1")
		return tag.RowsAffected(), err
	})
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.Code != "25006" || pg.Code != string(out) {
		t.Fatalf("Grail %v, Rails %q", err, out)
	}
	var name string
	if err := db.QueryRow(ctx, "SELECT name FROM products WHERE id=1").Scan(&name); err != nil || name != "Coffee" {
		t.Fatal(name, err)
	}
}
