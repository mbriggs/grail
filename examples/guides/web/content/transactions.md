# Count only committed imports

A buyer sends two products. The first saves successfully. The second has no name, so the shop rejects the whole batch. What should the progress counter show?

Zero. The first insert succeeded, but the transaction rolled back. You’ll test that case before trying a batch that succeeds.

## Choose when to count {#boundary}

If your code owns the outer transaction, update the counter when the transaction returns successfully. A helper that can also run inside someone else's transaction has a harder job. Its write can succeed and still be undone later.

Choose where to do the work by asking what would happen if the process stopped just after the commit.

| Work | Where to do it |
| --- | --- |
| Write a product and its supplier ID | Save both in the same transaction. |
| Advance a progress counter in memory | Register `AfterCommit` on the transaction. The counter can disappear on restart. |
| Schedule a message to the buyer | [Enqueue a job](/guides/restocks#sale) in the transaction so a worker can find it after restart. |

[Campfire](https://github.com/mbriggs/grail/blob/main/examples/campfire/accounts/authentication.go) makes the same choice when a user changes their password. It removes sessions in the database and asks open sockets to disconnect after commit. If that notification fails, the sockets still check the session before delivering messages.

## Import two products {#import}

In the [SQLite shop](/guides/shop), create `domain/import_test.go`. Pass the same transaction handle to `Save` and `AfterCommit`. A callback registered on the pool runs immediately because the pool has no way to know which transaction you mean.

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

Follow the two calls to `TransactionFunc`. The outer call receives the pool and starts a transaction. The inner call receives `tx` and creates a savepoint. Releasing a savepoint passes its callbacks to the enclosing transaction.

1. In the first batch, the cup’s savepoint succeeds. The blank name returns an error. The outer transaction rolls back the cup and discards its callback.
2. In the second batch, both savepoints succeed. The counter still reads zero inside the transaction. Both callbacks run after the commit, before `batch` returns.

Try replacing `return sqlite.AfterCommit(tx, count)` with a call to `count()` followed by `return nil`. Run the test. The cup disappears from the database on rollback, but the counter reads one. Restore `AfterCommit` before continuing.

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

Open the same edit page twice. Save a new count in the first tab. In the second, change only the name and submit. The original shop also posts the old count. [Reproduce the lost update](/guides/records#form) in a test. A transaction around each save cannot protect the time a seller spends reading the page.

When generating a scaffold for shared editing, include `lock_version:integer` alongside the editable fields. [Try the same two-tab edit on a parcel](/guides/migrations#stale). The generated form carries the version the seller saw. If the row has changed, the shop returns 409, shows the unsaved values and links to the latest version. Let the seller decide which changes to keep. Retrying automatically with the new version can overwrite a colleague’s work.

Both adapters return the same [`core.ErrStale`](https://pkg.go.dev/github.com/mbriggs/grail/record/core#ErrStale) when a version check fails. You can handle that conflict in a shared form without importing either database driver.

For existing forms, adding the column alone leaves the browser unaware of the revision. Carry it from the original read to the write and check it before assigning fields. [Stockroom's product edit](https://github.com/mbriggs/grail/blob/main/examples/store/inventory/product.go) shows the domain check.
