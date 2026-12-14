package models

import (
	"errors"
	"testing"
	"time"

	"grail/record"
)

// Both engines run this test against compiled generated models. The indexes
// have the same intent, expressed using each engine's own syntax.
func testNamedIndexes(t *testing.T, db indexDB) {
	t.Run("new", func(t *testing.T) { testDraftDefaults(t, db) })
	t.Run("counters", func(t *testing.T) { testCounterWrites(t, db) })
	t.Run("touch", func(t *testing.T) { testTouch(t, db) })
	t.Run("bulk timestamps", func(t *testing.T) { testBulkTimestamps(t, db) })
	ctx := t.Context()
	p := Titles
	rows := func(title, state, note string) []record.Row[Title] {
		return []record.Row[Title]{{p.Tenant.Set(3), p.Title.Set(title), p.State.Set(state), p.Note.Set(note)}}
	}
	const name = "catalog (folded)"
	opts := record.UpsertOptions[Title]{UniqueIndex: name}
	first, err := Titles.UpsertAll(ctx, db, rows("Paper", "live", "first"), opts)
	if err != nil || len(first) != 1 {
		t.Fatal(first, err)
	}
	if first[0].revision == nil || first[0].revision.Note != "first" {
		t.Fatal("bulk revision", first)
	}
	skipped, err := Titles.InsertAll(ctx, db, rows("paper", "live", "skip"), record.InsertOptions[Title]{UniqueIndex: name})
	if err != nil || len(skipped) != 0 {
		t.Fatal(skipped, err)
	}
	changed, err := Titles.UpsertAll(ctx, db, rows("PAPER", "live", "changed"), opts)
	if err != nil || len(changed) != 1 || changed[0].ID != first[0].ID || changed[0].Title != "PAPER" || changed[0].Note != "changed" {
		t.Fatal(changed, err)
	}
	draft, err := Titles.UpsertAll(ctx, db, rows("Paper", "draft", "draft"), opts)
	if err != nil || len(draft) != 1 || draft[0].ID == first[0].ID {
		t.Fatal(draft, err)
	}
	opts.UpdateOnly = record.Targets[Title]{p.Tenant}
	if _, err := Titles.UpsertAll(ctx, db, rows("Paper", "live", "change key"), opts); err == nil {
		t.Fatal("explicit key update")
	}
	for _, invalid := range []string{"catalog_nonunique", "catalog_deferred", "missing", "catalog (folded) WHERE false"} {
		if _, err := Titles.InsertAll(ctx, db, rows("wrong", "live", "bad"), record.InsertOptions[Title]{UniqueIndex: invalid}); err == nil {
			t.Fatal(invalid)
		}
	}
}

func testBulkTimestamps(t *testing.T, db indexDB) {
	ctx := t.Context()
	p := Titles
	const index = "catalog (folded)"
	row := func(title, note string) []record.Row[Title] {
		return []record.Row[Title]{{p.Tenant.Set(42), p.Title.Set(title), p.State.Set("live"), p.Note.Set(note)}}
	}
	defaultTime := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	inserted, err := Titles.InsertAll(ctx, db, row("import", "inserted"), record.InsertOptions[Title]{UniqueIndex: index, SkipTimestamps: true})
	if err != nil || len(inserted) != 1 || inserted[0].CreatedAt != nil || !inserted[0].UpdatedAt.Equal(defaultTime) {
		t.Fatal(inserted, err)
	}
	opts := record.UpsertOptions[Title]{UniqueIndex: index, SkipTimestamps: true}
	for _, title := range []string{"import", "new"} {
		out, err := Titles.UpsertAll(ctx, db, row(title, "updated "+title), opts)
		if err != nil || len(out) != 1 || out[0].CreatedAt != nil || !out[0].UpdatedAt.Equal(defaultTime) || out[0].Note != "updated "+title {
			t.Fatal(out, err)
		}
	}
	explicit := row("import", "manual")
	stamp := time.Date(2002, 1, 1, 0, 0, 0, 0, time.UTC)
	explicit[0] = append(explicit[0], p.UpdatedAt.Set(stamp))
	out, err := Titles.UpsertAll(ctx, db, explicit, opts)
	if err != nil || len(out) != 1 || !out[0].UpdatedAt.Equal(stamp) {
		t.Fatal(out, err)
	}
	opts.SkipTimestamps = false
	out, err = Titles.UpsertAll(ctx, db, row("import", "automatic"), opts)
	if err != nil || len(out) != 1 || !out[0].UpdatedAt.After(stamp) {
		t.Fatal(out, err)
	}
	out, err = Titles.UpsertAll(ctx, db, row("normal", "fresh"), opts)
	if err != nil || len(out) != 1 || out[0].CreatedAt == nil {
		t.Fatal(out, err)
	}
}

func testCounterWrites(t *testing.T, db indexDB) {
	ctx := t.Context()
	p := Tallies
	stamp := time.Unix(1699999999, 0).UTC()
	row, err := Tallies.UpdateCounters(ctx, db, "a", 1, record.Add(p.Likes, 3), record.Add(p.Replies, -1), record.TouchAt(p.CountedAt, stamp))
	if err != nil || row.Likes == nil || *row.Likes != 3 || row.Replies == nil || *row.Replies != -1 || row.LockVersion != 1 || row.CountedAt == nil || !row.CountedAt.Equal(stamp) {
		t.Fatal(row, err)
	}
	rows, err := Tallies.UpdateCountersWhere(ctx, db, p.Where(p.Tenant.Eq("a")), record.Add(p.Likes, -2), record.Touch(p.CountedAt))
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	for _, r := range rows {
		if r.Tenant != "a" || r.CountedAt == nil || !r.CountedAt.After(stamp) || r.Likes == nil {
			t.Fatal(r)
		}
		if r.Slot == 1 && (*r.Likes != 1 || r.LockVersion != 2) || r.Slot == 2 && (*r.Likes != -2 || r.LockVersion != 1) {
			t.Fatal(r)
		}
	}
	other, err := Tallies.Find(ctx, db, "b", 1)
	if err != nil || other.Likes != nil || other.LockVersion != 0 {
		t.Fatal(other, err)
	}
	testRecounts(t, db)
}

func testRecounts(t *testing.T, db indexDB) {
	ctx := t.Context()
	p, events := Tallies, TallyEvents
	parent, err := p.Where(p.Tenant.Eq("a"), p.Slot.Eq(1)).Preload(p.TallyEvents).First(ctx, db)
	if err != nil || parent.revision == nil || parent.revision.TallyEvents != nil || len(parent.TallyEvents) != 3 {
		t.Fatal(parent, err)
	}
	for _, child := range parent.TallyEvents {
		if child.revision == nil || child.revision.ID != child.ID {
			t.Fatal("preload revision", child)
		}
	}
	stamp := time.Unix(1700000000, 0).UTC()
	replies := p.TallyEvents.Where(events.Kind.Eq("reply")).Order(events.ID.Desc())
	rows, err := Tallies.UpdateCountersWhere(ctx, db, p.Where(p.Tenant.Eq("a")),
		record.Recount(p.Likes, p.TallyEvents), record.Recount(p.Replies, replies), record.TouchAt(p.CountedAt, stamp))
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	for _, r := range rows {
		if r.Tenant != "a" || r.Likes == nil || r.Replies == nil || r.CountedAt == nil || !r.CountedAt.Equal(stamp) {
			t.Fatal(r)
		}
		if r.Slot == 1 && (*r.Likes != 3 || *r.Replies != 2 || r.LockVersion != 3) ||
			r.Slot == 2 && (*r.Likes != 0 || *r.Replies != 0 || r.LockVersion != 2) {
			t.Fatal(r)
		}
	}
	path := p.ParentsThroughTallyEvents.WhereThrough(events.Kind.Eq("reply")).Where(events.Kind.Eq("post"))
	row, err := Tallies.UpdateCounters(ctx, db, "a", 1, record.Recount(p.Likes, path.Distinct()), record.Recount(p.Replies, path))
	if err != nil || row.Likes == nil || *row.Likes != 1 || row.Replies == nil || *row.Replies != 2 || row.LockVersion != 4 || !row.CountedAt.Equal(stamp) {
		t.Fatal(row, err)
	}
	row, err = Tallies.UpdateCounters(ctx, db, "a", 1,
		record.Recount(p.Likes, path.WhereThrough(events.ID.Eq(2))),
		record.Recount(p.Replies, path.Where(events.ID.Eq(3))))
	if err != nil || row.Likes == nil || *row.Likes != 1 || row.Replies == nil || *row.Replies != 0 {
		t.Fatal(row, err)
	}
	event, err := TallyEvents.UpdateCounters(ctx, db, 1, record.Recount(events.Children, events.TallyEvents))
	if err != nil || event.Children == nil || *event.Children != 2 {
		t.Fatal(event, err)
	}
	if _, err := TallyEvents.UpdateCounters(ctx, db, 1, record.Recount(events.Children, events.Parent)); err == nil {
		t.Fatal("accepted forward reference as a collection")
	}
}

func testTouch(t *testing.T, db indexDB) {
	ctx := t.Context()
	p := Visits
	for i := int64(1); i <= 3; i++ {
		row, err := Visits.Create(ctx, db, p.ID.Set(i), p.Name.Set("visit"))
		if err != nil || row.CreatedOn.IsZero() || row.UpdatedAt.IsZero() || row.UpdatedOn.Format(time.DateOnly) != "2001-01-01" || row.LockVersion != 0 {
			t.Fatal(row, err)
		}
	}
	when := time.Date(2019, 3, 1, 0, 15, 0, 0, time.FixedZone("E", 5*3600))
	opts := record.TouchOptions[Visit]{Time: &when, Columns: record.Timestamps[Visit]{p.SeenAt, p.CreatedOn, p.UpdatedAt, p.SeenAt}}
	row, err := Visits.Touch(ctx, db, 1, 0, opts)
	if err != nil || !row.UpdatedAt.Equal(when) || row.SeenAt == nil || !row.SeenAt.Equal(when) || row.UpdatedOn.Format(time.DateOnly) != "2019-03-01" || row.CreatedOn != row.UpdatedOn || row.LockVersion != 1 {
		t.Fatal(row, err)
	}
	if _, err := Visits.Touch(ctx, db, 1, 0); !errors.Is(err, record.ErrStale) {
		t.Fatal(err)
	}
	opts.PreserveLockVersion = true
	past := when.Add(-48 * time.Hour)
	opts.Time = &past
	if _, err := Visits.Touch(ctx, db, 1, 0, opts); !errors.Is(err, record.ErrStale) {
		t.Fatal(err)
	}
	row, err = Visits.Touch(ctx, db, 1, 1, opts)
	if err != nil || row.LockVersion != 1 || !row.UpdatedAt.Equal(past) {
		t.Fatal(row, err)
	}
	if _, err := Visits.Touch(ctx, db, 1, 0); !errors.Is(err, record.ErrStale) {
		t.Fatal(err)
	}

	scope := p.Where(p.ID.In(1, 2))
	rows, err := Visits.TouchWhere(ctx, db, scope, record.TouchOptions[Visit]{Columns: record.Timestamps[Visit]{p.SeenAt}})
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	for _, v := range rows {
		if !v.UpdatedAt.Equal(rows[0].UpdatedAt) || v.SeenAt == nil || !v.UpdatedAt.Equal(*v.SeenAt) || v.UpdatedOn.Format(time.DateOnly) != v.UpdatedAt.Format(time.DateOnly) || v.ID == 1 && (v.LockVersion != 2 || v.CreatedOn.Format(time.DateOnly) != "2019-02-27") || v.ID == 2 && v.LockVersion != 1 {
			t.Fatal(v)
		}
	}
	if rows, err := Visits.TouchWhere(ctx, db, p.Where(p.ID.Eq(100))); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	other, err := Visits.Find(ctx, db, 3)
	if err != nil || other.SeenAt != nil || other.LockVersion != 0 {
		t.Fatal(other, err)
	}
	input := []record.Row[Visit]{{p.ID.Set(3), p.Name.Set("visit")}}
	same, err := Visits.UpsertAll(ctx, db, input, record.UpsertOptions[Visit]{})
	if err != nil || len(same) != 1 || !same[0].UpdatedOn.Equal(other.UpdatedOn) || !same[0].UpdatedAt.Equal(other.UpdatedAt) {
		t.Fatal(same, err)
	}
	input[0][1] = p.Name.Set("renamed")
	input[0] = append(input[0], p.CreatedOn.Set(time.Unix(0, 0).UTC()))
	changed, err := Visits.UpsertAll(ctx, db, input, record.UpsertOptions[Visit]{})
	if err != nil || len(changed) != 1 || !changed[0].CreatedOn.Equal(other.CreatedOn) || changed[0].UpdatedOn.Equal(other.UpdatedOn) {
		t.Fatal(changed, err)
	}
	if _, err := Visits.TouchWhere(ctx, nil, p); err == nil {
		t.Fatal("unfiltered touch")
	}
	if _, err := Visits.TouchWhere(ctx, nil, scope, opts); err == nil {
		t.Fatal("unversioned bulk touch")
	}
	if _, err := Tallies.Touch(ctx, nil, "a", 1, 0); err == nil {
		t.Fatal("touch without timestamp targets")
	}
	a, err := Tallies.Touch(ctx, db, "b", 1, 0, record.TouchOptions[Tally]{Time: &past, Columns: record.Timestamps[Tally]{Tallies.CountedAt}})
	if err != nil || a.CountedAt == nil || !a.CountedAt.Equal(past) || a.LockVersion != 1 {
		t.Fatal(a, err)
	}
}

// Compare drafts with the engine's own evaluation. A computed default is
// deliberately absent from the draft and available on the returned row.
func testDraftDefaults(t *testing.T, db indexDB) {
	draft := Preferences.New()
	stored, err := Preferences.Create(t.Context(), db, Preferences.ID.Set(1))
	if err != nil {
		t.Fatal(err)
	}
	if draft.revision != nil || stored.revision == nil || stored.revision.revision != nil {
		t.Fatal("unexpected revision state", draft, stored)
	}
	testRevisions(t, db, stored)
	if stored.Computed != 9 || draft.Computed != 0 || draft.ID != 0 || draft.Amount == nil || draft.Note == nil {
		t.Fatal(stored, draft)
	}
	stored.ID, stored.Computed = 0, 0
	if d := Preferences.Diff(&stored, &draft); d.Any() {
		t.Fatal(d.Names(), stored, draft)
	}
	*draft.Note = "changed"
	*draft.Amount = 0
	fresh := Preferences.New()
	if *fresh.Amount != 7 || *fresh.Note != "first\nsecond" || fresh.Label != "O'Connor" || !fresh.Enabled || fresh.Delta != -5 {
		t.Fatal(fresh)
	}
}

func testRevisions(t *testing.T, db indexDB, stored Preference) {
	ctx := t.Context()
	p := Preferences
	check := func(row Preference) {
		t.Helper()
		if row.revision == nil || row.revision.revision != nil || p.Diff(row.revision, &row).Any() {
			t.Fatal("missing or inaccurate revision", row)
		}
		copy := row
		*copy.Note = "edited"
		if *row.revision.Note != "first\nsecond" || !p.Diff(row.revision, &copy).Changed(p.Note) {
			t.Fatal("revision changed with proposal")
		}
	}
	first, err := p.First(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	check(first)
	last, err := p.Last(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	check(last)
	found, err := p.FindMany(ctx, db, p.Key(stored.ID))
	if err != nil || len(found) != 1 {
		t.Fatal(found, err)
	}
	check(found[0])
	count := 0
	err = p.FindEach(ctx, db, record.BatchOptions[Preference]{Size: 1}, func(row *Preference) error { count++; check(*row); return nil })
	if err != nil || count != 1 {
		t.Fatal(count, err)
	}
	updated, err := p.Update(ctx, db, stored.ID, p.Label.Set("changed"))
	if err != nil {
		t.Fatal(err)
	}
	check(updated)
	if stored.revision.Label == updated.revision.Label {
		t.Fatal("write replaced old revision")
	}
}
