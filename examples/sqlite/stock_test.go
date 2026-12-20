package sqlite

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testcases"
	record "github.com/mbriggs/grail/record/core"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

func TestStockDisplays(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "shop.db")
	db, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	display, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, display)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	p, err := (inventory.ProductInput{Name: "Tea", InventoryCount: 3}).Create(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	feed := StockFeed(display)
	results := make(chan cable.Message, 2)
	for range 2 {
		sub, subscribeErr := feed.Subscribe(ctx, StockTopic)
		if subscribeErr != nil {
			t.Fatal(subscribeErr)
		}
		defer sub.Close()
		go func() {
			m, nextErr := sub.Next(ctx)
			if nextErr != nil {
				t.Error(nextErr)
			}
			results <- m
		}()
	}
	var changes []StockChange
	stock := Stock{OnChange: func(change StockChange) {
		current, findErr := inventory.Products.Find(ctx, db, change.ProductID)
		if findErr != nil || current.InventoryCount != change.Count || current.LockVersion != change.Revision {
			t.Fatal(current, findErr)
		}
		changes = append(changes, change)
	}}
	if _, updateErr := stock.Update(ctx, db, p, 3); updateErr != nil {
		t.Fatal(updateErr)
	}
	// The savepoint can succeed while a later step aborts the entire change.
	abort := errors.New("order cancelled")
	_, err = sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (inventory.Product, error) {
		saved, updateErr := stock.Update(ctx, tx, p, 6)
		if updateErr != nil {
			return saved, updateErr
		}
		if len(changes) != 0 {
			t.Fatal(changes)
		}
		return saved, abort
	})
	if !errors.Is(err, abort) || len(changes) != 0 {
		t.Fatal(err, changes)
	}
	updated, err := stock.Update(ctx, db, p, 8)
	if err != nil {
		t.Fatal(err)
	}
	if _, updateErr := stock.Update(ctx, db, p, 7); !errors.Is(updateErr, record.ErrStale) {
		t.Fatal(updateErr)
	}
	for range 2 {
		m := <-results
		var change StockChange
		if decodeErr := json.Unmarshal(m.Payload, &change); decodeErr != nil || m.Position != 1 || change != (StockChange{p.ID, 8, 1}) {
			t.Fatal(m, change, decodeErr)
		}
	}
	if _, execErr := db.ExecContext(ctx, "CREATE TRIGGER fail BEFORE INSERT ON grail_cable_messages BEGIN SELECT raise(ABORT,'full'); END"); execErr != nil {
		t.Fatal(execErr)
	}
	_, err = sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (int, error) {
		if _, updateErr := stock.Update(ctx, tx, updated, 9); updateErr == nil {
			t.Fatal("accepted edit without notification")
		}
		current, findErr := inventory.Products.Find(ctx, tx, updated.ID)
		if findErr != nil || current.InventoryCount != 8 {
			t.Fatal(current, findErr)
		}
		return 0, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || changes[0] != (StockChange{p.ID, 8, 1}) {
		t.Fatal(changes)
	}
	if got, err := inventory.Products.Find(ctx, display, p.ID); err != nil || got.InventoryCount != 8 || got.LockVersion != 1 {
		t.Fatal(got, err)
	}
	if n, err := (cable.SQLite{DB: display}).Head(ctx, StockTopic); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestEncryptedStockReplay(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	shop, err := Open(ctx, filepath.Join(t.TempDir(), "shop.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, shop)
	product, err := (inventory.ProductInput{Name: "Coffee"}).Create(ctx, shop)
	if err != nil {
		t.Fatal(err)
	}
	product, err = UpdateStock(ctx, shop, product, 1)
	if err != nil {
		t.Fatal(err)
	}
	raw := cable.SQLite{DB: shop}
	cutoff, err := raw.Head(ctx, StockTopic)
	if err != nil || cutoff != 1 {
		t.Fatal(cutoff, err)
	}
	old, newKey := make([]byte, 32), make([]byte, 32)
	rand.Read(old)
	rand.Read(newKey)
	stock := func(keys ...[]byte) Stock {
		e, newEncryptionErr := cable.NewEncryption(keys...)
		if newEncryptionErr != nil {
			t.Fatal(newEncryptionErr)
		}
		e = e.WithPlaintextThrough(StockTopic, cutoff)
		return Stock{Encryption: &e}
	}
	product, err = stock(newKey, old).Update(ctx, shop, product, 2)
	if err != nil {
		t.Fatal(err)
	}
	product, err = stock(old, newKey).Update(ctx, shop, product, 3)
	if err != nil {
		t.Fatal(err)
	}
	messages, err := raw.Read(ctx, StockTopic, 0, 3)
	if err != nil || len(messages) != 3 {
		t.Fatal(err)
	}
	for i, m := range messages {
		if bytes.Contains(m.Payload, []byte("product_id")) != (i == 0) {
			t.Fatal("unexpected plaintext at", i)
		}
	}
	sub, err := stock(old, newKey).Feed(shop).Resume(StockTopic, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	for i := int64(1); i <= 3; i++ {
		m, err := sub.Next(ctx)
		var change StockChange
		if err != nil || json.Unmarshal(m.Payload, &change) != nil || change != (StockChange{product.ID, i, i}) {
			t.Fatal(change, err)
		}
	}
	limited := stock(newKey)
	limited.Encryption.MaxBytes = 1
	if _, err := limited.Update(ctx, shop, product, 4); !errors.Is(err, cable.ErrTooLarge) {
		t.Fatal(err)
	}
	if unchanged, err := inventory.Products.Find(ctx, shop, product.ID); err != nil || unchanged.LockVersion != 3 || unchanged.InventoryCount != 3 {
		t.Fatal(unchanged, err)
	}
	if head, err := raw.Head(ctx, StockTopic); err != nil || head != 3 {
		t.Fatal(head, err)
	}
}

// A combined view can wait for edits in two stores. A rollback in one
// store does not reverse the other store's independently committed edit.
func TestTwoStoreRefresh(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	openStore := func() (*sql.DB, inventory.Product) {
		db, err := Open(ctx, filepath.Join(t.TempDir(), "shop.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { testcases.Close(t, db) })
		p, err := (inventory.ProductInput{Name: "Tea", InventoryCount: 1}).Create(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		return db, p
	}
	a, teaA := openStore()
	b, teaB := openStore()
	read := func(db *sql.DB, p inventory.Product) inventory.Product {
		current, err := inventory.Products.Find(ctx, db, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		return current
	}
	var displays []int64
	refresh := func() { displays = append(displays, read(a, teaA).InventoryCount+read(b, teaB).InventoryCount) }
	abort := errors.New("cancel store A")
	for _, cancelA := range []bool{true, false} {
		_, err := sqlite.Transaction(ctx, a, func(left *sqlite.Tx) (int, error) {
			if _, err := UpdateStock(ctx, left, teaA, 5); err != nil {
				return 0, err
			}
			_, err := sqlite.Transaction(ctx, b, func(right *sqlite.Tx) (int, error) {
				if _, err := UpdateStock(ctx, right, teaB, teaB.InventoryCount+1); err != nil {
					return 0, err
				}
				return 0, record.AfterAllTransactionsCommit(refresh, sqlite.Callbacks(left), sqlite.Callbacks(right))
			})
			if err != nil {
				return 0, err
			}
			if len(displays) != 0 {
				t.Fatal("premature refresh", displays)
			}
			if cancelA {
				return 0, abort
			}
			return 0, nil
		})
		teaB = read(b, teaB)
		if cancelA {
			if !errors.Is(err, abort) || len(displays) != 0 || teaB.InventoryCount != 2 || read(a, teaA).InventoryCount != 1 {
				t.Fatal(err, displays, teaB)
			}
		} else if err != nil || len(displays) != 1 || displays[0] != 8 {
			t.Fatal(err, displays)
		}
	}
}

func TestStockIgnoresNameOnlyEdit(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "shop.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	p := inventory.Products
	old, err := inventory.Products.Create(ctx, db, p.Name.Set(" Tea "), p.InventoryCount.Set(3))
	if err != nil {
		t.Fatal(err)
	}
	stock := Stock{OnChange: func(StockChange) { t.Error("unexpected stock change") }}
	saved, err := stock.Update(ctx, db, old, 3)
	if err != nil {
		t.Fatal(err)
	}
	diff := inventory.Products.Diff(&old, &saved)
	if !diff.Changed(p.Name) || old.Name != " Tea " || saved.Name != "Tea" || !diff.Changed(p.LockVersion) || diff.Changed(p.InventoryCount) {
		t.Fatal(diff.Names())
	}
	var n int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM grail_cable_messages").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestCategoryDiffIgnoresAssociations(t *testing.T) {
	t.Parallel()
	before := inventory.Category{ID: 1, Name: "Tea"}
	after := before
	after.Parent = &after
	after.Categories = []inventory.Category{before}
	if inventory.Categories.Diff(&before, &after).Any() {
		t.Fatal("association change marked a column")
	}
	after.ParentID = &before.ID
	got := inventory.Categories.Diff(&before, &after)
	if !got.Changed(inventory.Categories.ParentID) || before.ParentID != nil || *after.ParentID != 1 {
		t.Fatal(got)
	}
}

func TestEncryptedStockBatch(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	shop, err := Open(ctx, filepath.Join(t.TempDir(), "shop.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, shop)
	key := make([]byte, 32)
	rand.Read(key)
	enc, err := cable.NewEncryption(key)
	if err != nil {
		t.Fatal(err)
	}
	stock := Stock{Encryption: &enc}
	batch := make([]cable.Broadcast, 1025)
	for i := range batch {
		payload, encodeErr := json.Marshal(StockChange{ProductID: int64(i + 1), Count: 8, Revision: 1})
		if encodeErr != nil {
			t.Fatal(encodeErr)
		}
		batch[i] = cable.Broadcast{Topic: StockTopic, Payload: payload}
	}
	abort := errors.New("cancel inventory import")
	for _, outcome := range []error{abort, nil} {
		_, err = sqlite.Transaction(ctx, shop, func(tx *sqlite.Tx) (int, error) {
			if broadcastBatchErr := (cable.SQLite{DB: tx}).Encrypted(enc).BroadcastBatch(ctx, batch); broadcastBatchErr != nil {
				return 0, broadcastBatchErr
			}
			return len(batch), outcome
		})
		if !errors.Is(err, outcome) {
			t.Fatal(err)
		}
		log := stock.log(cable.SQLite{DB: shop})
		messages, err := log.Read(ctx, StockTopic, 0, len(batch))
		if err != nil {
			t.Fatal(err)
		}
		if outcome != nil {
			if len(messages) != 0 {
				t.Fatal("rolled back messages", len(messages))
			}
			continue
		}
		if len(messages) != len(batch) {
			t.Fatal(len(messages))
		}
		for i, m := range messages {
			if m.Position != int64(i+1) || !bytes.Equal(m.Payload, batch[i].Payload) {
				t.Fatalf("unexpected stock change at %d", i+1)
			}
		}
	}
}

// A separate printer cannot participate in the stock transaction.
// The caller must distinguish a failed handoff from a failed edit.
func TestDeferredPrinter(t *testing.T) {
	ctx, shop := catalog(t)
	printer, err := Open(ctx, filepath.Join(t.TempDir(), "printer.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, printer)
	old, err := inventory.Products.Find(ctx, shop, 1)
	if err != nil {
		t.Fatal(err)
	}
	var handoff error
	var sent []StockChange
	stock := Stock{OnChange: func(change StockChange) {
		sent = append(sent, change)
		handoff = Labels.Enqueue(ctx, printer, change)
	}}
	abort := errors.New("cancel stock edit")
	_, err = sqlite.Transaction(ctx, shop.DB, func(tx *sqlite.Tx) (int, error) {
		if _, updateErr := stock.Update(ctx, tx, old, 10); updateErr != nil {
			return 0, updateErr
		}
		return 0, abort
	})
	if !errtree.Exact(err, abort) || len(sent) != 0 {
		t.Fatal(err, sent)
	}
	saved, err := stock.Update(ctx, shop.DB, old, 11)
	if err != nil || handoff != nil || len(sent) != 1 {
		t.Fatal(err, handoff, sent)
	}
	if _, execErr := printer.ExecContext(ctx, "PRAGMA query_only=ON"); execErr != nil {
		t.Fatal(execErr)
	}
	current, err := stock.Update(ctx, shop.DB, saved, 12)
	if err != nil || handoff == nil || len(sent) != 2 {
		t.Fatal(err, handoff, sent)
	}
	got, err := inventory.Products.Find(ctx, shop, 1)
	if err != nil || got.InventoryCount != 12 || got.LockVersion != current.LockVersion {
		t.Fatal(got, err)
	}
	if _, err := printer.ExecContext(ctx, "PRAGMA query_only=OFF"); err != nil {
		t.Fatal(err)
	}
	// Retry just the handoff. Repeating the inventory change would be wrong.
	if err := Labels.Enqueue(ctx, printer, sent[1]); err != nil {
		t.Fatal(err)
	}
	var printed []StockChange
	poll, registerErr := Labels.Handle(func(_ context.Context, _ int64, v StockChange) error { printed = append(printed, v); return nil }).Poll(printer)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	for _, want := range []bool{true, true, false} {
		if ok, err := poll(ctx); ok != want || err != nil {
			t.Fatal(ok, err)
		}
	}
	if printed[0] != (StockChange{1, 11, saved.LockVersion}) || printed[1] != (StockChange{1, 12, current.LockVersion}) {
		t.Fatal(printed)
	}
}

func TestStockChannel(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "shop.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	tea, err := (inventory.ProductInput{Name: "Tea", InventoryCount: 3}).Create(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	connected := true
	channel, err := actioncable.Forward[json.RawMessage](ctx, StockFeed(db), StockTopic, func(context.Context) error {
		if !connected {
			return actioncable.ErrReject
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer channel.Close()
	saved, err := UpdateStock(ctx, db, tea, 8)
	if err != nil {
		t.Fatal(err)
	}
	if _, updateStockErr := UpdateStock(ctx, db, saved, 9); updateStockErr != nil {
		t.Fatal(updateStockErr)
	}
	var got []StockChange
	err = channel.Stream(ctx, func(_ context.Context, value any) error {
		if !connected {
			t.Fatal("revoked display received stock", value)
		}
		raw, encodeErr := json.Marshal(value)
		if encodeErr != nil {
			return encodeErr
		}
		var change StockChange
		if decodeErr := json.Unmarshal(raw, &change); decodeErr != nil {
			return decodeErr
		}
		got = append(got, change)
		connected = false
		return nil
	})
	if !errtree.Exact(err, actioncable.ErrReject) || len(got) != 1 || got[0] != (StockChange{tea.ID, 8, saved.LockVersion}) {
		t.Fatal(got, err)
	}
}

func TestStockQueries(t *testing.T) {
	ctx, shop := catalog(t)
	product, err := inventory.Products.Find(ctx, shop.DB, 1)
	if err != nil {
		t.Fatal(err)
	}
	db, takeCount := testdb.SQLiteQueries(t, shop.DB)
	// BEGIN, guarded update, broadcast and COMMIT.
	saved, err := UpdateStock(ctx, db, product, 8)
	if count := takeCount(); err != nil || saved.InventoryCount != 8 || count != 4 {
		t.Fatalf("update used %d calls, count %d, error %v", count, saved.InventoryCount, err)
	}
	// A stale writer rolls back without publishing.
	_, err = UpdateStock(ctx, db, product, 9)
	if count := takeCount(); !errors.Is(err, record.ErrStale) || count != 3 {
		t.Fatalf("stale update used %d calls, error %v", count, err)
	}
}
