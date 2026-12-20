package domain

import (
	"encoding/json"
	"errors"
	"testing"

	"example.com/shop/internal/testapp"
	"github.com/mbriggs/grail/record"
)

func mustPreference[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func TestOrderPreferences(t *testing.T) {
	ctx := t.Context()
	db := testapp.Database(t)
	prefs := OrderPreferences
	order := mustPreference(Orders.Create(ctx, db, Orders.Number.Set("gift")))
	row := mustPreference(prefs.Create(ctx, db, prefs.OrderID.Set(order.ID)))
	load := func() OrderPreference { return mustPreference(prefs.Find(ctx, db, order.ID)) }
	change := func(a, b *bool) []*bool {
		if a == nil && b == nil || a != nil && b != nil && *a == *b {
			return nil
		}
		return []*bool{a, b}
	}
	gift := func(o OrderPreference) *bool { return mustPreference(mustPreference(o.Preferences()).Gift()) }
	receipt := func(o OrderPreference) *bool { return mustPreference(mustPreference(o.Preferences()).Receipt()) }
	draft := mustPreference(row.Preferences())
	trace := []any{mustPreference(draft.Gift()), prefs.Changes(row).Any()}
	row.Note = "leave at door"
	mustPreference(prefs.Save(ctx, db, row))
	row = load()
	trace = append(trace, row.Settings)
	mustSet := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	draft = mustPreference(row.Preferences())
	mustSet(draft.SetGift(new(true)))
	trace = append(trace, change(gift(row), mustPreference(draft.Gift())), change(receipt(row), mustPreference(draft.Receipt())) != nil)
	mustSet(draft.SetGift(nil))
	edit := mustPreference(row.WithPreferences(draft))
	trace = append(trace, change(gift(row), gift(edit)) != nil, prefs.Changes(edit).Changed(prefs.Settings), draft)
	saved := mustPreference(prefs.Save(ctx, db, edit))
	trace = append(trace, change(gift(row), gift(saved)) != nil)

	initial := Preferences{"gift": json.RawMessage("false"), "future": json.RawMessage(`{"id":9007199254740993}`)}
	mustPreference(prefs.Save(ctx, db, mustPreference(saved.WithPreferences(initial))))
	row, stale := load(), load()
	draft = mustPreference(row.Preferences())
	mustSet(draft.SetReceipt(nil))
	_, present := draft["receipt"]
	mustSet(draft.SetGift(new(true)))
	mustSet(draft.SetGift(new(false)))
	reverted := mustPreference(row.WithPreferences(draft))
	trace = append(trace, present, prefs.Changes(reverted).Any())
	if got := mustPreference(prefs.Save(ctx, db, reverted)); got.LockVersion != row.LockVersion {
		t.Fatal("reversion advanced version")
	}
	mustSet(draft.SetGift(new(true)))
	edit = mustPreference(row.WithPreferences(draft))
	trace = append(trace, change(gift(row), gift(edit)), change(receipt(row), receipt(edit)) != nil)
	saved = mustPreference(prefs.Save(ctx, db, edit))
	baseline, ok := prefs.Original(saved)
	if !ok {
		t.Fatal("no saved revision")
	}
	trace = append(trace, change(gift(row), gift(saved)), change(gift(baseline), gift(saved)) != nil)
	late := mustPreference(stale.Preferences())
	mustSet(late.SetReceipt(new(true)))
	if _, err := prefs.Save(ctx, db, mustPreference(stale.WithPreferences(late))); !errors.Is(err, record.ErrStale) {
		t.Fatal("expected stale preferences", err)
	}
	row = load()
	trace = append(trace, mustPreference(row.Preferences()))
	draft = mustPreference(row.Preferences())
	mustSet(draft.SetReceipt(new(false)))
	saved = mustPreference(prefs.Save(ctx, db, mustPreference(row.WithPreferences(draft))))
	trace = append(trace, change(receipt(row), receipt(saved)), change(gift(row), gift(saved)) != nil)
	bad := Preferences{"gift": json.RawMessage(`"false"`)}
	if err := bad.SetGift(new(true)); err == nil || string(bad["gift"]) != `"false"` {
		t.Fatal("unexpected flag type overwritten")
	}
	if _, err := saved.WithPreferences(Preferences{"gift": json.RawMessage("{")}); err == nil {
		t.Fatal("invalid JSON accepted")
	}
	cleared := mustPreference(prefs.Save(ctx, db, mustPreference(saved.WithPreferences(nil))))
	if cleared.Settings != nil || load().Settings != nil {
		t.Fatal("clearing preferences must restore SQL NULL")
	}
	t.Log("order preferences", string(mustPreference(json.Marshal(trace))))
}
