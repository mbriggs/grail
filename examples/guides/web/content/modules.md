# Modules

Give each part of a growing app its own package, with its own tables and rules.

A new app has one package for its data, called `domain`. That’s a good place to start, and a small app can stay there. Once an app does several different things, such as writing posts and sending bills, split it into modules. In Grail, a module is a Go package that owns some tables, the queries on them and the rules about them. All of them still run as one program with one database. This is often called a modular monolith.

## Know when to split {#when}

Start a second module when a part of the app has tables and rules that the rest doesn’t need to know about. Billing, a newsletter and a stock room are typical ones. You’d name it that way when you talk about the app.

Tables stay together if they refer to each other a lot, or if one action nearly always changes them both. An invoice and its lines are one module, not two. Most apps need a few modules, and none needs one for each table.

`domain` is a module like the others. Keep in it what the app is mainly about, or move that out too under a better name. It doesn’t have to exist.

## Start a module {#start}

Name the module with `--in` when you generate a table.

```bash
grail generate scaffold --in billing Invoice user:references title:string cents:bigint
grail db:migrate
```

The first command creates the folder `billing` and adds it to `grail.json`. `grail generate model` takes `--in` too. The next table for the same module is added to its list.

```json
{
  "records": [
    {"package": "domain", "output": "domain/records.gen.go", "associations": true},
    {"package": "billing", "output": "billing/records.gen.go", "associations": true, "tables": ["invoices"]}
  ]
}
```

The records are now in `billing/records.gen.go`, and the form’s rules in `billing/invoice/input.go`. Code says `billing.Invoices` and `domain.Users`. Put the module’s other Go files beside them, and its SQL in `billing/queries.sql`.

The pages don’t move. They’re at `/invoices`, in `web/controllers/invoices` and `web/views/invoices`.

`domain` has no `tables` in `grail.json`, so it gets every table that isn’t listed elsewhere. With several modules, give it a list as well. Then you can’t put a table there by accident, because `grail db:generate` stops at one without a module. Put a table that only your SQL uses [in `sql_only`](/guides/find-records#sql).

## Write through the owner {#write}

Only the module that owns a table should change it. For other modules, it has a function that keeps its rules.

```go
// Bill writes an invoice.
func Bill(ctx context.Context, db record.DB, userID int64, title string, cents int64) (Invoice, error) {
	if cents <= 0 {
		return Invoice{}, ErrAmount
	}
	return Invoices.Create(ctx, db,
		Invoices.UserID.Set(userID),
		Invoices.Title.Set(title),
		Invoices.Cents.Set(cents),
	)
}
```

This is a rule for you and your team. Nothing in Grail or the database stops another module from writing. The generated form doesn’t call `Bill` either. It saves with the rules in `billing/invoice/input.go`, so check the amount in its `Validate` too.

Two modules can share a [transaction](/guides/transactions). Pass it to both, and either everything is saved or nothing is.

```go
// Publish puts a sponsored post online and bills for it.
func Publish(ctx context.Context, db record.DB, postID, sponsorID, cents int64) (billing.Invoice, error) {
	return record.Transaction(ctx, db, func(tx record.Tx) (billing.Invoice, error) {
		if err := domain.Publish(ctx, tx, postID); err != nil {
			return billing.Invoice{}, err
		}
		return billing.Bill(ctx, tx, sponsorID, "Sponsored post", cents)
	})
}
```

This function uses two modules, so it’s in a package above both, here `sponsors`. A short one can be in the controller.

## Keep imports going one way {#imports}

An invoice belongs to a user, so `billing` imports `domain`. Then `domain` can’t import `billing`, as Go refuses packages that import each other.

If you run into that, look for the function that needs both modules, and move it above them, like `Publish`. If many need both, the two are probably one module.

You don’t need interfaces, events or copies of the other module’s types for this. Call its functions.

## Read across modules {#read}

The foreign key from `invoices` to `users` is a real one, whatever package they’re in. But `invoice.User` and [Preload](/guides/relations#preload) only exist within a package. Load the other module’s records with a second query.

```go
// Customers returns the users that the invoices belong to, by ID.
func Customers(ctx context.Context, db record.DB, invoices []Invoice) (map[int64]domain.User, error) {
	var ids []int64
	for _, invoice := range invoices {
		ids = append(ids, invoice.UserID)
	}
	users, err := domain.Users.Where(domain.Users.ID.In(ids...)).All(ctx, db)
	byID := map[int64]domain.User{}
	for _, user := range users {
		byID[user.ID] = user
	}
	return byID, err
}
```

That’s two queries for the page, however many invoices it shows.

A report that combines many tables is easier [in SQL](/guides/find-records#sql). Give it a package that owns no tables, and list that in `grail.json`. If you forget, `grail db:generate` stops and prints the line to add.

```json
{"package": "reports", "output": "reports/queries.gen.go", "tables": []}
```

Its queries in `reports/queries.sql` may read any table.

```sql
-- name: BilledByUser :many
-- result: email string, cents int64
SELECT u.email_address AS email, CAST(sum(i.cents) AS BIGINT) AS cents
FROM invoices i JOIN users u ON u.id = i.user_id
GROUP BY u.id, u.email_address
ORDER BY cents DESC, email;
```

Run `grail db:generate`, and call `reports.BilledByUser(ctx, db)`.

## Divide a big module {#divide}

A module can outgrow its package while its tables still belong together. Leave the tables and their records where they are, and give each activity a package in a folder below. Say that reminders about unpaid invoices have become a lot of code.

```json
{"package": "reminders", "output": "billing/reminders/queries.gen.go", "tables": []}
```

Its SQL is in `billing/reminders/queries.sql`, and may write to the module’s tables. To the rest of the app, this is all still billing.

```sql
-- name: RaiseInvoices :exec
-- params: before time.Time, fee int64
UPDATE invoices SET cents = cents + :fee
WHERE created_at < :before;
```

`reminders` imports `billing`, so `billing` can’t import `reminders`. Relations and `Preload` keep working for all of them, because the records stay in one package. Try this before you split the tables.

## Move a table {#move}

A table that started in `domain` can move later. The database doesn’t change, so there’s no migration. Say `receipts` should be in `billing`.

1. Add `"receipts"` to the `tables` of `billing` in `grail.json`. If `domain` has a list, remove it there. Remove [lists through other tables](/guides/relations#through) that need it, too.
2. Move its input with `git mv domain/receipt billing/receipt`. Move the functions and queries about receipts as well, and change the `package` line of those Go files.
3. Run `grail db:generate`.
4. Run `go vet ./...`, then `go test ./...`, and fix what they report. Imports change, and `domain.Receipt` becomes `billing.Receipt`.

If a page or other code used a relation such as `receipt.Post` and the post stays behind, that field is gone. Load the post with a query, as above. If you’d have to do that in many places, the table may belong where it was.

If nothing is left in a module, remove it from `grail.json` and delete its `records.gen.go`. Grail doesn’t delete that file.

Leave the names of job queues as they are. Jobs that are waiting were stored under the old name.

## Group pages {#pages}

Folders in `web` are about addresses, not modules. `grail generate controller admin/Invoices --from invoices title` puts pages at `/admin/invoices`, and they still use `billing`. One page can show records from several modules.

## Where to go next {#next}

[Relations](/guides/relations) connects tables within a module. [Transactions](/guides/transactions) covers changes that belong together.
