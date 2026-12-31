package models

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/record"
)

// Both engines run this test against compiled generated models. The indexes
// have the same intent, expressed using each engine's own syntax.
func testNamedIndexes(t *testing.T, db indexDB) {
	t.Run("rule defaults", func(t *testing.T) { testRuleDefaultHistories(t, db) })
	t.Run("computed revision", func(t *testing.T) { testComputedRevision(t, db) })
	t.Run("new", func(t *testing.T) { testDraftDefaults(t, db) })
	t.Run("binary defaults", func(t *testing.T) { testBinaryDefaults(t, db) })
	t.Run("counters", func(t *testing.T) { testCounterWrites(t, db) })
	t.Run("touch", func(t *testing.T) { testTouch(t, db) })
	t.Run("null defaults", func(t *testing.T) { testNullDefaults(t, db) })
	t.Run("date changes", func(t *testing.T) { testDateChanges(t, db) })
	t.Run("calendar defaults", func(t *testing.T) { testCalendarDefaults(t, db) })
	t.Run("bulk timestamps", func(t *testing.T) { testBulkTimestamps(t, db) })
	t.Run("save", func(t *testing.T) { testSave(t, db) })
	t.Run("locked save", func(t *testing.T) { testLockedSave(t, db) })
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

func testDateChanges(t *testing.T, db indexDB) {
	ctx := t.Context()
	west := time.FixedZone("west", -5*3600)
	start := time.Date(2024, 2, 29, 0, 0, 0, 0, time.UTC)
	same := time.Date(2024, 2, 29, 23, 30, 0, 0, west)
	previous := start.In(west)
	p := Titles
	original, err := p.Create(ctx, db, p.Tenant.Set(8), p.Title.Set("dates"), p.State.Set("draft"), p.Note.Set("dates"), p.PublishedOn.Set(start), p.UpdatedAt.Set(start))
	if err != nil {
		t.Fatal(err)
	}
	row := original
	row.PublishedOn = &same
	if p.Diff(&original, &row).Changed(p.PublishedOn) {
		t.Error("time of day changed DATE")
	}
	saved, err := p.Save(ctx, db, row)
	if err != nil || !saved.UpdatedAt.Equal(original.UpdatedAt) {
		t.Errorf("same day rewrote record: %v, %v", saved, err)
	}
	row.PublishedOn = &previous
	delta := p.Diff(&original, &row)
	if !delta.Changed(p.PublishedOn) || row.PublishedOn == nil || *row.PublishedOn != previous {
		t.Error("lost change to previous calendar day", delta)
	}
	saved, err = p.Save(ctx, db, row)
	if err != nil || saved.PublishedOn == nil || saved.PublishedOn.Format(time.DateOnly) != "2024-02-28" {
		t.Fatalf("lost date write: %v, %v", saved, err)
	}
	saved.PublishedOn = nil
	saved, err = p.Save(ctx, db, saved)
	if err != nil || saved.PublishedOn != nil {
		t.Fatal("lost NULL date", err)
	}

	a := Visit{CreatedOn: start, UpdatedAt: start}
	b := Visit{CreatedOn: previous, UpdatedAt: previous}
	if d := Visits.Diff(&a, &b); !d.Changed(Visits.CreatedOn) || d.Changed(Visits.UpdatedAt) {
		t.Error("DATE and timestamp comparison", d.Names())
	}
}

func testCalendarDefaults(t *testing.T, db indexDB) {
	ctx := t.Context()
	p := Titles
	draft := p.New()
	want := time.Date(2000, 12, 31, 18, 15, 1, 123456000, time.UTC)
	if draft.PublishedOn == nil || draft.PublishedOn.Format(time.DateOnly) != "2024-02-29" ||
		draft.ReviewAt == nil || !draft.ReviewAt.Equal(want) || draft.ComputedAt != nil {
		t.Fatal("wrong calendar defaults", draft)
	}
	stored, err := p.Create(ctx, db, p.Tenant.Set(0), p.Title.Set("defaults"), p.State.Set("draft"), p.Note.Set("database clock"))
	if err != nil {
		t.Fatal(err)
	}
	delta := p.Diff(&draft, &stored)
	if delta.Changed(p.PublishedOn) || delta.Changed(p.ReviewAt) || delta.Changed(p.UpdatedAt) || stored.ComputedAt == nil {
		t.Fatal("draft disagrees with database", delta.Names())
	}
	draft.Title, draft.State, draft.Note = "edit", "draft", "cleared time"
	draft.ReviewAt = nil
	*draft.PublishedOn = draft.PublishedOn.AddDate(0, 0, 1)
	saved, err := p.Save(ctx, db, draft)
	if err != nil || saved.ReviewAt != nil || saved.ComputedAt == nil || saved.PublishedOn == nil ||
		saved.PublishedOn.Format(time.DateOnly) != "2024-03-01" || p.New().PublishedOn.Day() != 29 {
		t.Fatal(saved, err)
	}
}

func testNullDefaults(t *testing.T, db indexDB) {
	ctx := t.Context()
	p := Titles
	draft := p.New()
	draft.Title, draft.State = "zero tenant", "draft"
	row, err := p.Save(ctx, db, draft)
	if err != nil || row.Tenant != 0 || row.CreatedAt == nil || row.UpdatedOn == nil || row.UpdatedAt.UTC().Year() != 2000 {
		t.Fatal(row, err)
	}
	explicit, err := p.Create(ctx, db, p.Tenant.Set(0), p.Title.Set("explicit null"), p.State.Set("draft"), p.Note.Set("null defaults"), p.CreatedAt.Null(), p.UpdatedOn.Null())
	if err != nil || explicit.CreatedAt != nil || explicit.UpdatedOn != nil {
		t.Fatal(explicit, err)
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
	if err != nil || len(inserted) != 1 || inserted[0].CreatedAt != nil || inserted[0].UpdatedOn != nil || !inserted[0].UpdatedAt.Equal(defaultTime) {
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
	if err != nil || len(out) != 1 || out[0].CreatedAt == nil || out[0].UpdatedOn == nil {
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
	parent, err := relationOf(p.Collection).Where(p.Tenant.Eq("a"), p.Slot.Eq(1)).Preload(p.TallyEvents).First(ctx, db)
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
	if draft.revision != &draftPreference || stored.revision == nil || stored.revision.revision != nil {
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
	draft := p.New()
	if p.Changes(draft).Any() || p.Changes(Preference{Label: "literal"}).Any() {
		t.Fatal("unexpected initial changes")
	}
	draft.Note = nil
	if _, ok := p.Original(Preference{}); ok {
		t.Fatal("untracked original")
	}
	baseline, ok := p.Original(draft)
	if !ok || !p.Changes(draft).Changed(p.Note) || baseline.Note == nil || baseline.revision != nil {
		t.Fatal(baseline)
	}
	*baseline.Note = "tampered"
	if *p.New().Note != "first\nsecond" || *draft.revision.Note != "first\nsecond" {
		t.Fatal("exposed draft defaults")
	}
	check := func(row Preference) {
		t.Helper()
		if row.revision == nil || row.revision.revision != nil || p.Diff(row.revision, &row).Any() {
			t.Fatal("missing or inaccurate revision", row)
		}
		copy := row
		*copy.Note = "edited"
		if *row.revision.Note != "first\nsecond" || !p.Changes(copy).Changed(p.Note) {
			t.Fatal("revision changed with proposal")
		}
	}
	first, err := p.First(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	check(*first)
	last, err := p.Last(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	check(*last)
	found, err := relationOf(p.Collection).FindMany(ctx, db, p.Key(stored.ID))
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

// The second writer's mask describes its intent independently of the
// database state after the first writer. Exercise disjoint and overlapping
// writes and the unchanged case on both engines.
func testSave(t *testing.T, db indexDB) {
	ctx := t.Context()
	p := Preferences
	if _, err := p.Save(ctx, nil, Preference{ID: 1}); err == nil {
		t.Fatal("saved an untracked row")
	}
	for first := 0; first < 4; first++ {
		for second := 0; second < 4; second++ {
			id := int64(100 + first*4 + second)
			draft := p.New()
			draft.ID = id
			draft.Rate = 0
			draft.Adjustment = nil
			draft.Note = nil
			draft.Enabled = false
			*draft.Amount = 0
			initial, err := p.Save(ctx, db, draft)
			if err != nil || initial.Rate != 0 || initial.Adjustment != nil || initial.ID != id || initial.Computed != 9 || initial.Note != nil || initial.Enabled || initial.Amount == nil || *initial.Amount != 0 || draft.Computed != 0 {
				t.Fatal(draft, initial, err)
			}
			if _, err := p.Save(ctx, db, draft); err == nil {
				t.Fatal("duplicate draft became an update")
			}
			other, err := p.Find(ctx, db, id)
			if err != nil {
				t.Fatal(err)
			}
			label, amount := initial.Label, int64(0)
			for i, mask := range []int{first, second} {
				proposal := []Preference{initial, other}[i]
				moved := proposal
				moved.ID = 1
				if _, err := p.Save(ctx, db, moved); err == nil || !strings.Contains(err.Error(), "edited primary key") {
					t.Fatal("saved an edited key", err)
				}
				if mask&1 != 0 {
					label = []string{"first", "second"}[i]
					proposal.Label = label
				}
				if mask&2 != 0 {
					amount = int64(i + 1)
					*proposal.Amount = amount
				}
				changes := p.Changes(proposal)
				if changes.Changed(p.Label) != (mask&1 != 0) || changes.Changed(p.Amount) != (mask&2 != 0) || changes.Changed(p.ID) {
					t.Fatalf("writer %d mask %d: %v", i, mask, changes.Names())
				}
				got, err := p.Save(ctx, db, proposal)
				if err != nil || got.ID != id || got.Label != label || got.Amount == nil || *got.Amount != amount || got.revision == nil || p.Changes(got).Any() {
					t.Fatalf("masks %d/%d writer %d: got %+v, %v; want %q/%d", first, second, i, got, err, label, amount)
				}
				if proposal.ID != id || *proposal.revision.Amount != 0 || proposal.revision.Label != "O'Connor" {
					t.Fatal("mutated proposal or revision")
				}
			}
			persisted, err := p.Find(ctx, db, id)
			if err != nil || persisted.Label != label || *persisted.Amount != amount {
				t.Fatal(persisted, err)
			}
		}
	}
}

func testLockedSave(t *testing.T, db indexDB) {
	ctx := t.Context()
	p := Tallies
	draft := p.New()
	draft.Tenant = "save"
	initial, err := p.Save(ctx, db, draft) // slot zero is required
	if err != nil || initial.Slot != 0 || initial.LockVersion != 0 {
		t.Fatal(initial, err)
	}
	other, err := p.Find(ctx, db, "save", 0)
	if err != nil {
		t.Fatal(err)
	}
	edited := initial
	edited.LockVersion = 17
	likes := int64(4)
	edited.Likes = &likes
	for _, slot := range []int64{0, 1} { // either part of the key
		moved := edited
		if moved.Slot = slot; slot == 0 {
			moved.Tenant = "a"
		}
		if _, moveErr := p.Save(ctx, db, moved); moveErr == nil || !strings.Contains(moveErr.Error(), "edited primary key") {
			t.Fatal("saved an edited key", moveErr)
		}
	}
	saved, err := p.Save(ctx, db, edited)
	if err != nil || saved.Tenant != "save" || saved.Slot != 0 || saved.LockVersion != 1 || *saved.Likes != 4 {
		t.Fatal(saved, err)
	}
	for _, change := range []bool{false, true} {
		other.LockVersion = 1 // stale precondition cannot be replaced
		if change {
			other.Replies = &likes
		}
		if _, err := p.Save(ctx, db, other); !errors.Is(err, record.ErrStale) {
			t.Fatal("stale proposal", change, err)
		}
	}
	fresh, err := p.Save(ctx, db, saved)
	if err != nil || fresh.LockVersion != 1 || fresh.Replies != nil || *fresh.Likes != 4 {
		t.Fatal(fresh, err)
	}
	fresh.Likes = nil
	cleared, err := p.Save(ctx, db, fresh)
	if err != nil || cleared.LockVersion != 2 || cleared.Likes != nil {
		t.Fatal(cleared, err)
	}
}

func testBinaryDefaults(t *testing.T, db indexDB) {
	p := Preferences
	draft := p.New()
	check := func(row Preference) {
		t.Helper()
		if string(row.Literal) != "varbinary_default" || string(row.LooksHex) != "0xDEADBEEF" || row.EmptyBytes == nil || *row.EmptyBytes == nil || len(*row.EmptyBytes) != 0 || row.Arbitrary == nil || string(*row.Arbitrary) != "\x00'\\\xff" {
			t.Fatalf("unexpected binary defaults: %v %v %#v %#v", row.Literal, row.LooksHex, row.EmptyBytes, row.Arbitrary)
		}
	}
	check(draft)
	draft.ID = 50
	draft.Literal[0] = 'V'
	(*draft.Arbitrary)[1] = 0
	draft.EmptyBytes = nil
	original, ok := p.Original(draft)
	if !ok {
		t.Fatal("no draft original")
	}
	check(original)
	original.Literal[0] = 'X'
	(*original.Arbitrary)[1] = 'X'
	check(*draft.revision)
	check(p.New())
	saved, err := p.Save(t.Context(), db, draft)
	if err != nil || string(saved.Literal) != "Varbinary_default" || string(*saved.Arbitrary) != "\x00\x00\\\xff" || saved.EmptyBytes != nil {
		t.Fatal(saved, err)
	}
}

func testComputedRevision(t *testing.T, db indexDB) {
	ctx := t.Context()
	p := Titles
	row, err := p.Create(ctx, db, p.Tenant.Set(42), p.Title.Set("Tea"), p.State.Set("draft"), p.Note.Set("computed"))
	if err != nil {
		t.Fatal(err)
	}
	before, err := p.Find(ctx, db, row.ID)
	if err != nil || before.Folded != "tea" || before.revision.Folded != "" {
		t.Fatal(before, err)
	}
	edit := before
	edit.Folded = "ignored"
	edit.Title = "Mint"
	edit.ID++
	original, ok := p.Original(edit)
	if !ok || original.revision != nil || original.ID != row.ID || original.Title != "Tea" || original.Folded != "" {
		t.Fatal("unexpected original", original)
	}
	if d := p.Changes(edit); !d.Changed(p.Title) || len(d.Names()) != 1 {
		t.Fatal(d.Names())
	}
	edit.ID = row.ID
	after, err := p.Save(ctx, db, edit)
	if err != nil || after.Folded != "mint" || after.revision.Folded != "" {
		t.Fatal(after, err)
	}
	if p.Changes(after).Any() || !p.Diff(&before, &after).Changed(p.Folded) {
		t.Fatal("Diff missed the recomputed value")
	}
}
