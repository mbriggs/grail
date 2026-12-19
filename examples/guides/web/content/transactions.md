# Count only committed imports

A buyer sends a list of products. The shop accepts the whole list or rejects it. A progress counter should count only the products that made it into the catalog.

## Choose when to count {#boundary}

If your code owns the outer transaction, update the counter when the transaction returns successfully. A helper that can also run inside someone else's transaction has a harder job. Its write can succeed and still be undone later.

Use `AfterCommit` for a local effect you can afford to lose if the process exits. For work that must survive a restart, [enqueue a job in the transaction](/guides/restocks#sale).

## Import two products {#import}

In the [SQLite shop](/guides/getting-started), create `domain/import_test.go`. Pass the transaction handle down to both the generated input and the callback. The pool would run a commit callback immediately.

```go
package domain

import (
	"context"
	"testing"

	"example.com/shop/db"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

func importProduct(ctx context.Context, db sqlite.DB, in ProductInput, count func()) error {
	return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		if _, err := in.Save(ctx, tx, 0); err != nil {
			return err
		}
		return sqlite.AfterCommit(tx, count)
	})
}

func TestImport(t *testing.T) {
	db := testdb.SQLite(t, database.Migrations)
	ctx := t.Context()
	imported := 0
	batch := func(names ...string) error {
		return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
			for _, name := range names {
				in := ProductInput{Name: name, InventoryCount: 1}
				if err := importProduct(ctx, tx, in, func() { imported++ }); err != nil {
					return err
				}
			}
			if imported != 0 {
				t.Error("counted before commit")
			}
			return nil
		})
	}
	if err := batch("Cup", ""); err == nil {
		t.Fatal("accepted a blank name")
	}
	if found, err := Products.Exists(ctx, db); err != nil || found || imported != 0 {
		t.Fatalf("rollback: found %v, counted %d, error %v", found, imported, err)
	}
	if err := batch("Cup", "Plate"); err != nil {
		t.Fatal(err)
	}
	if imported != 2 {
		t.Fatalf("counted %d imports, want 2", imported)
	}
}
```

```bash
go test -count=1 -v ./domain -run '^TestImport$'
```

The inner transaction creates a savepoint. When it succeeds, the outer transaction takes responsibility for its callbacks. A blank name on the second row rolls back the first insert and drops its callback. On the second attempt both callbacks run before the outer call returns.

This small batch demonstrates per-row validation. For a large import, validate the input in chunks and consider a bulk insert with one callback for the batch.

## Try PostgreSQL {#postgresql}

In the [PostgreSQL shop](/guides/migrations#postgresql), copy the test and replace the imports with these.

```go
import (
	"context"
	"os"
	"testing"

	"example.com/pgshop/db"
	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/testdb"
)
```

Change both `*sqlite.Tx` arguments to `pgx.Tx`. Change each remaining `sqlite.` prefix to `record.`. Replace the database setup with this call, using a dedicated test server where the test role may create databases. Run the same test command.

```go
db := testdb.Postgres(t, os.Getenv("GRAIL_APP_TEST_URL"), database.Migrations)
```

## Handle an uncertain outcome {#rollback}

`AfterRollback` can clean up local state when a savepoint or its enclosing transaction rolls back. If the connection fails during commit, the database may already have accepted the writes. Grail skips both kinds of callback when it cannot establish the outcome. Check durable state before repeating an import. A unique supplier batch ID can make that check straightforward.

## Catch an edit from an old page {#stale}

Open the same edit page twice. Save a new count in the first tab. In the second, change only the name and submit. The original shop also posts the old count. A transaction around each save cannot protect the time a seller spends reading the page.

When generating a new scaffold for shared editing, include `lock_version:integer` alongside the editable fields. The generated form carries the revision. The write compares it with the current row inside the transaction. A stale submission gets 409. Ask the seller to review the latest values before trying again. Automatically resubmitting with the latest revision can silently overwrite a colleague's change.

For existing forms, adding the column alone leaves the browser unaware of the revision. Carry it from the original read to the write and check it before assigning fields. [Stockroom's product edit](https://github.com/mbriggs/grail/blob/main/examples/store/inventory/product.go) shows the domain check.
