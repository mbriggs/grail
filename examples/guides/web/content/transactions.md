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

In the [SQLite shop](/guides/shop), create `domain/import_test.go`. Pass the same transaction handle to `Save` and `AfterCommit`. Only a transaction has `AfterCommit`, so passing the pool by mistake doesn’t compile.

```go
package domain_test

import (
	"context"
	"testing"

	"example.com/shop/domain"
	"example.com/shop/domain/product"
	"example.com/shop/internal/testapp"
	"github.com/mbriggs/grail/record"
)

func importProduct(ctx context.Context, db record.DB, in product.Input, count func()) error {
	return db.Transaction(ctx, func(tx record.Tx) error {
		if _, err := in.Save(ctx, tx, 0); err != nil {
			return err
		}
		return tx.AfterCommit(count)
	})
}

func TestImport(t *testing.T) {
	db := testapp.Records(t)
	ctx := t.Context()
	imported := 0
	batch := func(names ...string) error {
		return db.Transaction(ctx, func(tx record.Tx) error {
			for _, name := range names {
				in := product.Input{Name: name, InventoryCount: 1}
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
	if found, err := domain.Products.Exists(ctx, db); err != nil || found || imported != 0 {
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

Follow the two calls to `db.Transaction`. The outer call uses the pool and starts a transaction. The inner call receives `tx` and creates a savepoint. Releasing a savepoint passes its callbacks to the enclosing transaction.

1. In the first batch, the cup’s savepoint succeeds. The blank name returns an error. The outer transaction rolls back the cup and discards its callback.
2. In the second batch, both savepoints succeed. The counter still reads zero inside the transaction. Both callbacks run after the commit, before `batch` returns.

Try replacing `return tx.AfterCommit(count)` with a call to `count()` followed by `return nil`. Run the test. The cup disappears from the database on rollback, but the counter reads one. Restore `AfterCommit` before continuing.

This small batch demonstrates per-row validation. For a large import, validate the input in chunks and consider a bulk insert with one callback for the batch.

## Try PostgreSQL {#postgresql}

In the [PostgreSQL shop](/guides/migrations#postgresql), copy the test unchanged and run the same command with [a role that can create databases](/guides/records#postgresql). The test helper wraps the PostgreSQL pool with `pg.Wrap`. Both versions pass a `record.Tx` to each callback.

## Handle an uncertain outcome {#rollback}

`AfterRollback` can clean up local state when a savepoint or its enclosing transaction rolls back. If the connection fails during commit, the database may already have accepted the writes. Grail skips both kinds of callback when it cannot establish the outcome. Check durable state before repeating an import. A unique supplier batch ID can make that check straightforward.

## Catch an edit from an old page {#stale}

Open the same edit page twice. Save a new count in the first tab. In the second, change only the name and submit. The original shop also posts the old count. [Reproduce the lost update](/guides/records#form) in a test. A transaction around each save cannot protect the time a seller spends reading the page.

When generating a scaffold for shared editing, include `lock_version:integer` alongside the editable fields. [Try the same two-tab edit on a parcel](/guides/migrations#stale). The generated form carries the version the seller saw. If the row has changed, the shop returns 409, shows the unsaved values and links to the latest version. Let the seller decide which changes to keep. Retrying automatically with the new version can overwrite a colleague’s work.

Both adapters return the same [`record.ErrStale`](https://pkg.go.dev/github.com/mbriggs/grail/record#ErrStale) when a version check fails. You can handle that conflict in a shared form without importing either database driver.

## Add version checks to an existing form {#add-version}

Adding the column alone leaves the browser unaware of the revision. Carry it from the page the seller read to the write. These steps change the product scaffold from the [shop tutorial](/guides/shop#scaffold). Commit your shop first. The other guides use a product without a version, so go back to that commit before you continue with them.

Create a migration with `bin/grail generate migration AddLockVersionToProducts`. Put the first statement above its divider and the second below. Then run `bin/grail db:migrate`.

```sql
ALTER TABLE products ADD COLUMN lock_version INTEGER NOT NULL DEFAULT 0;
```

```sql
ALTER TABLE products DROP COLUMN lock_version;
```

On PostgreSQL, write `BIGINT` instead of `INTEGER` so the generated field is an `int64` there too.

In `domain/product/input.go`, add `version int64` as the last argument of `Save`. Compare it inside the transaction, right after the check that the product was found.

```go
if row.LockVersion != version {
	return domain.Product{}, record.ErrStale
}
```

In the products controller, import `github.com/mbriggs/grail/record` and make these changes.

- Add `.WithConflict(record.ErrStale)` to the end of the `productForms` line.
- Bind `Update` and `Destroy` with `web.WithVersion` instead of `web.WithID`.
- Add `version int64` as the last argument of `save` and `Destroy`. Pass it to `in.Save` and `domain.Products.Destroy`. `Create` calls `c.save(ctx, 0, 0)`.
- Pass `domain.Product{LockVersion: version}` to `productFields`, so a rejected form keeps the version the seller saw.

Replace the form in `web/views/products/edit.html.grail`.

```grail
{% if data.Stale %}
	<p class="error" role="alert">This record changed while you were editing. Your changes were not saved.</p>
	<p>{{ LinkTo("Review the latest version", data.EditorPath()) }}</p>
	<fieldset disabled>
		<legend>Your unsaved changes</legend>
		{% FieldsFor(data) do |f| %}{{ f.Rows() }}{% end %}
	</fieldset>
{% else %}
	{% FormWith(data) do |f| %}
		{{ HiddenFieldTag("version", data.Version) }}
		{{ f.Rows() }}
		{{ f.Submit("Save product") }}
	{% end %}
{% end %}
```

Replace the delete button in `show.html.grail` too.

```grail
{% FormTag(view.Paths.Show(data.ID), method: "delete") do |f| %}
	{{ HiddenFieldTag("version", data.LockVersion) }}
	{{ f.Submit("Delete product") }}
{% end %}
```

The generated request test now fails because it sends no version. Send `version` with each edit and delete, then submit the same edit twice and expect 409 the second time.
