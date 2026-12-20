# Save a record

One clerk corrects a product name while another counts two more mugs. Save both changes, then see how a form can accidentally put the old count back.

## Start with a draft {#draft}

Open `domain/records.gen.go` in the [shop](/guides/shop). A `Product` holds the values of one row. The table handle `Products` knows how to read and write those rows. You can try both in a test without starting the server.

Create `domain/records_test.go`. This test adds a mug to a private SQLite database, removes it and checks that the same ID no longer finds a product. If you use [PostgreSQL](#postgresql), make the three setup changes below before running the test.

```go
package domain

import (
	"database/sql"
	"errors"
	"testing"

	database "example.com/shop/db"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

func TestProductEdits(t *testing.T) {
	ctx := t.Context()
	db := testdb.SQLite(t, database.Migrations)
	p := Products
	draft := p.New()
	draft.Name = "Mug"
	draft.InventoryCount = 5
	saved, err := p.Save(ctx, db, draft)
	if err != nil {
		t.Fatal(err)
	}
	if !p.IsNew(draft) || !p.IsPersisted(saved) || p.Changes(saved).Any() {
		t.Fatal("expected a draft and a saved product with no pending edits")
	}

	if _, err := p.Destroy(ctx, db, saved.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Find(ctx, db, saved.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("find after delete: got %v, want no rows", err)
	}
}
```

Run the test from the shop directory.

```bash
go test -count=1 -v ./domain -run '^TestProductEdits$'
```

`New` builds a draft in memory. `Save` inserts it and returns a separate value with the ID and timestamps from the database. Keep that return value. Saving the draft again asks for another insert.

`IsNew` and `IsPersisted` describe the Go value in your hand. Neither queries the database. Even after `Destroy`, `p.IsPersisted(saved)` is still true. The final `Find` checks what’s in the database now.

Try replacing `draft := p.New()` with `draft := Product{}`. Run the test again. Expect `cannot save untracked Product`. The literal has neither a draft marker nor an original row to compare against. Restore `p.New()`.

## Keep the new count {#changes}

Insert this code immediately before the call to `p.Destroy`. The first clerk reads a count of five. The second clerk uses `Update` to set the count to seven. The first clerk still has the old copy.

```go
edit, err := p.Find(ctx, db, saved.ID)
if err != nil {
	t.Fatal(err)
}
if _, err := p.Update(ctx, db, saved.ID, p.InventoryCount.Set(7)); err != nil {
	t.Fatal(err)
}

edit.Name = "Enamel mug"
changes := p.Changes(edit)
if !changes.Changed(p.Name) || changes.Changed(p.InventoryCount) {
	t.Fatal("expected only the name to change")
}
updated, err := p.Save(ctx, db, edit)
if err != nil {
	t.Fatal(err)
}
if updated.Name != "Enamel mug" || updated.InventoryCount != 7 {
	t.Fatalf("got %q with %d in stock", updated.Name, updated.InventoryCount)
}
```

Run the same command. Why does the test pass when `edit.InventoryCount` still holds five?

`Find` kept a copy of the original row. `Changes` compares the editable fields with that copy. Both counts are five. Only the name changed, so `Save` leaves the database’s count alone. The returned product has the corrected name and seven mugs.

## Reproduce a lost update {#overwrite}

Replace the line that calls `p.Save(ctx, db, edit)` with this explicit update.

```go
updated, err := p.Update(ctx, db, edit.ID,
	p.Name.Set(edit.Name),
	p.InventoryCount.Set(edit.InventoryCount),
)
```

Run the test. Expect `got "Enamel mug" with 5 in stock`. Each `Set` asks the database to write that value, even if it’s zero or came from an old copy. Remove the inventory assignment and run the test again. It passes. Restore the original `Save` line.

Use `Update` when you already know which fields to write. Use `Save` when you have edited a record and want Grail to work out what changed. If both clerks edit the same field, either approach can overwrite the first edit. [Check the version](/guides/transactions#stale) when the second writer should see a conflict.

## Follow a form submission {#form}

Open `domain/product.go`. The shop’s `ProductInput.Save` validates the submitted fields before it calls the generated methods. A direct call to `Products.Save` skips that application rule.

Try the same rename through the form’s input type. Replace the `Save` line once more.

```go
form := ProductInput{Name: edit.Name, InventoryCount: edit.InventoryCount}
updated, err := form.Save(ctx, db, edit.ID)
```

The test fails with five in stock again. The scaffold loads the row when the request arrives. The form submitted five, which differs from the seven it just loaded. Grail sees a change to both fields.

For a rename screen, accept only the name and update only that column. For a full edit, send the version the clerk saw when opening the page. Restore the original `Save` line and check that the test passes.

## Try PostgreSQL {#postgresql}

Start in the [PostgreSQL shop](/guides/migrations#postgresql) with `GRAIL_APP_TEST_URL` set. [testdb.Postgres](https://pkg.go.dev/github.com/mbriggs/grail/testdb#Postgres) creates a private database and drops it after the test. The test role needs `CREATEDB`.

1. Change `example.com/shop/db` to `example.com/pgshop/db`.
2. Replace the whole import `_ "modernc.org/sqlite"` with `"os"`.
3. Replace the line that calls `testdb.SQLite` with this one.

```go
db := testdb.Postgres(t, os.Getenv("GRAIL_APP_TEST_URL"), database.Migrations)
```

Run the same test from the PostgreSQL shop directory. Repeat the lost update and restore `Save`. Both engines preserve the count when you write just the name.
