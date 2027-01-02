# Transactions and locking

Save several changes as one, and keep two people from undoing each other’s work.

The examples sell seats for events. An event has a `seats_left` column, and a booking belongs to an event.

## Save everything or nothing {#all-or-nothing}

A booking takes a seat and adds a row. If one of them fails, the other shouldn’t stay. Put both in a transaction.

```go
func Book(ctx context.Context, db record.DB, eventID int64, name string) (Booking, error) {
	return record.Transaction(ctx, db, func(tx record.Tx) (Booking, error) {
		if _, err := Events.UpdateCounters(ctx, tx, eventID, record.Add(Events.SeatsLeft, -1)); err != nil {
			return Booking{}, err
		}
		return Bookings.Create(ctx, tx, Bookings.EventID.Set(eventID), Bookings.Name.Set(name))
	})
}
```

If the function returns an error or panics, the database forgets everything in it. If it returns without one, the database saves all of it at once. That last step can fail too, so look at the error before you tell anyone that it worked.

`record.Transaction` returns a value as well as an error. When you only need the error, call `db.Transaction(ctx, func(tx record.Tx) error { … })`.

Use `tx` for everything inside. A call with `db` runs outside the transaction and stays when the rest is undone. On SQLite it can wait for the transaction around it, which waits for the call. `grail lint` finds these as `transaction-escape`.

## Keep it short {#short}

Other writers may have to wait until a transaction ends. On SQLite, all of them do. So read files, call other services and resize pictures before it starts.

Email and calls to other services don’t belong inside for another reason. They can’t be undone. Queue [a job](/guides/jobs) with `tx` instead. The job is saved with your changes, or not at all, and it’s still there if the server stops right after.

## Use one function inside another {#nested}

`Book` starts its own transaction. You can still call it within a larger one, because it takes any `record.DB`. Pass it `tx`.

```go
err := db.Transaction(ctx, func(tx record.Tx) error {
	for _, name := range names {
		if _, err := Book(ctx, tx, eventID, name); err != nil {
			return err
		}
	}
	return nil
})
```

The family gets all its seats or none. Inside, `Book` uses a savepoint, which is a mark that the database can go back to. So you can also choose to ignore an error from `Book`. Its own changes are gone, and the rest goes on.

That matters on PostgreSQL. After a failed statement, it refuses everything else in the transaction until you go back to a savepoint. If you expect a statement to fail, give it a `tx.Transaction` of its own.

## Do something after it’s saved {#after-commit}

`AfterCommit` takes a function that runs once the changes are saved. If they’re undone, it never runs. In a transaction inside another one, it waits for the outer one.

```go
if err := tx.AfterCommit(func() { seatsSold.Add(1) }); err != nil {
	return err
}
```

Use it for small things in memory, such as a counter or a cached value. If the server stops at that moment, the function is lost, so anything that has to happen should be a job. `AfterRollback` is the opposite, and runs when the changes were undone.

Sometimes the connection breaks while the database is saving, and nobody knows whether it did. Neither function runs then. Look in the database before you try again.

## Let the database decide {#conditional}

`Book` has a mistake. With one seat left, two people can book at the same moment, and `seats_left` becomes -1. Reading the number first doesn’t help on PostgreSQL, because both can read 1.

Put the condition into the write, and see whether a row changed.

```go
free := Events.Where(Events.ID.Eq(eventID), Events.SeatsLeft.Gt(0))
sold, err := Events.UpdateCountersWhere(ctx, tx, free, record.Add(Events.SeatsLeft, -1))
if err != nil {
	return Booking{}, err
}
if len(sold) == 0 {
	return Booking{}, ErrSoldOut
}
```

The second write waits for the first and then finds no seat. This is the simplest way, and it works the same on both databases. Add a `CHECK (seats_left >= 0)` [to the table](/guides/database#constraints) as well, so that no other code can get it wrong.

## Lock a row while you decide {#lock}

Some decisions need more than one condition. You might read the event and its bookings, and then work out a price. On PostgreSQL, lock the event first.

```go
event, err := Events.Where(Events.ID.Eq(eventID)).ForUpdate().Take(ctx, tx)
```

Anyone else who wants to lock or change this row now waits until your transaction ends. Plain reads don’t wait. `ForUpdate` only makes sense in a transaction, since the lock ends with it.

| Add | If somebody else has the row |
| --- | --- |
| Nothing | Wait for it |
| `.NoWait()` | Return an error at once |
| `.SkipLocked()` | Leave the row out, for example to take the next free one |

SQLite has no locks on rows, and refuses `ForUpdate`. It doesn’t need them here. `record.Transaction` lets one writer in at a time, so nothing can change between your read and your write.

## Try again after a deadlock {#retry}

Ada’s transaction locks event 1 and wants event 2. Ben’s locks event 2 and wants event 1. Neither can go on, so PostgreSQL stops one of them with an error. Lock rows in the same order everywhere, such as by ID, and this can’t happen.

`record.IsRetryable` recognizes such an error. It also recognizes SQLite’s, when a write has waited five seconds for its turn. Nothing was saved, so you can run the whole transaction again.

```go
booking, err := Book(ctx, db, eventID, name)
if record.IsRetryable(err) {
	booking, err = Book(ctx, db, eventID, name)
}
```

Retry around the outermost transaction, never inside it. In a [job](/guides/jobs) you don’t need this, because a failed job is tried again anyway.

## Notice an old form {#stale}

A transaction lasts for one request. It can’t help when Ada opens a form, goes to lunch, and then saves over what Ben changed meanwhile. For that, give the table a `lock_version` column. Each save adds one to it, and a save with an old number is refused with `record.ErrStale`.

A scaffold writes all of this for you if you name the column.

```bash
grail generate scaffold Event name:string seats_left:integer lock_version:integer
```

The form carries the number along. Ada gets her text back with a message, and a link to what Ben saved. Don’t save again with the new number on your own, since that’s what the check is there to prevent.

## Add the check to a form you have {#add-version}

Add the column in a migration. On PostgreSQL, write `BIGINT`.

```sql
ALTER TABLE events ADD COLUMN lock_version INTEGER NOT NULL DEFAULT 0;
```

In `domain/event/input.go`, give `Save` another argument, `version int64`. Compare it where the row has just been read.

```go
if row.LockVersion != version {
	return domain.Event{}, record.ErrStale
}
```

Then make these changes in the controller.

- Add `.WithConflict(record.ErrStale)` to the end of the `eventForms` line.
- Bind `Update` and `Destroy` with `web.WithVersion` instead of `web.WithID`.
- Add `version int64` to the arguments of `save` and `Destroy`, and pass it on to `in.Save` and `domain.Events.Destroy`. `Create` calls `c.save(ctx, 0, 0)`.
- Pass `domain.Event{LockVersion: version}` to `eventFields`, so that a form with a mistake keeps its number.

The edit page sends the number, and shows what to do if it’s old.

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
		{{ f.Submit("Save event") }}
	{% end %}
{% end %}
```

A delete button needs it too.

```grail
{% FormTag(view.Paths.Show(data.ID), method: "delete") do |f| %}
	{{ HiddenFieldTag("version", data.LockVersion) }}
	{{ f.Submit("Delete event") }}
{% end %}
```

Send `version` in the generated test as well, and add a second save with the old number that expects 409.

## Read several things as of one moment {#snapshot}

A report with a total and a list can disagree with itself if somebody saves between its two queries. Read both from one snapshot. On SQLite, use [`sqlite.Snapshot`](https://pkg.go.dev/github.com/mbriggs/grail/record/sqlite#Snapshot). Others can write meanwhile, which `record.Transaction` wouldn’t allow.

```go
report, err := sqlite.Snapshot(ctx, db, func(tx record.DB) (Report, error) {
	events, err := Events.Order(Events.ID.Asc()).All(ctx, tx)
	if err != nil {
		return Report{}, err
	}
	booked, err := Bookings.Count(ctx, tx)
	return Report{Events: events, Booked: booked}, err
})
```

On PostgreSQL, a normal transaction sees what others save while it runs. Ask for a fixed view with [`pg.Transaction`](https://pkg.go.dev/github.com/mbriggs/grail/record/pg#Transaction) and the connection pool.

```go
fixed := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
events, err := pg.Transaction(ctx, pool, fixed, func(tx pgx.Tx) ([]Event, error) {
	return Events.All(ctx, pg.Wrap(tx))
})
```

## Test it {#test}

Test that a failure leaves nothing behind.

```go
func TestBookTogether(t *testing.T) {
	ctx, db := t.Context(), testapp.Records(t)
	e := domain.Events
	event, err := e.Create(ctx, db, e.Name.Set("Concert"), e.SeatsLeft.Set(2))
	if err != nil {
		t.Fatal(err)
	}
	err = domain.BookTogether(ctx, db, event.ID, "Ada", "Ben", "Cy")
	if !errors.Is(err, domain.ErrSoldOut) {
		t.Fatal(err)
	}
	if n, err := domain.Bookings.Count(ctx, db); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
```

`BookTogether` is the loop [from above](#nested). Two bookings worked before the third was refused, and both are gone.
