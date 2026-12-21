package models

import (
	"context"
	"database/sql"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"os"
	"slices"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

var filename = os.Getenv("TEST_SQLITE_PATH")

func openCatalog(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filename)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func catalogTx(t *testing.T) *sql.Tx {
	t.Helper()
	// testing cancels t.Context before cleanup. Let this cleanup own
	// rollback so database/sql cannot release the writer asynchronously
	// after the next test has already opened the same catalog.
	tx, err := openCatalog(t).BeginTx(context.WithoutCancel(t.Context()), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := tx.Rollback(); err != nil {
			t.Error(err)
		}
	})
	return tx
}

func TestTextDefaultOverrides(t *testing.T) {
	ctx := t.Context()
	tx := sqlite.Wrap(catalogTx(t))
	p := Preferences
	draft := p.New()
	draft.ID = 777
	draft.Code, draft.Status, draft.Description, draft.Archived = "", nil, nil, nil
	if names := p.Changes(draft).Names(); !slices.Equal(names, []string{"id", "code", "status", "description", "archived"}) {
		t.Errorf("pending changes %v", names)
	}
	saved, err := p.Save(ctx, tx, draft)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Code != "" || saved.Status != nil || saved.Description != nil || saved.Archived != nil {
		t.Fatalf("defaults replaced explicit edits: %+v", saved)
	}
}

func TestTimestampDefaultOverrides(t *testing.T) {
	tx := sqlite.Wrap(catalogTx(t))
	p := Preferences
	draft := p.New()
	draft.ID = 780
	draft.OpensAt, draft.ClosesAt, draft.CutoffAt = nil, nil, nil
	if names := p.Changes(draft).Names(); !slices.Equal(names, []string{"id", "opens_at", "closes_at", "cutoff_at"}) {
		t.Errorf("pending changes %v", names)
	}
	saved, err := p.Save(t.Context(), tx, draft)
	if err != nil {
		t.Fatal(err)
	}
	if saved.OpensAt != nil || saved.ClosesAt != nil || saved.CutoffAt != nil {
		t.Errorf("timestamp defaults replaced explicit NULLs: %v %v %v", saved.OpensAt, saved.ClosesAt, saved.CutoffAt)
	}
}

func TestBlobDefaultOverrides(t *testing.T) {
	tx := sqlite.Wrap(catalogTx(t))
	p := Preferences
	draft := p.New()
	draft.ID = 779
	draft.RawLabel, draft.RawCount, draft.RawRate, draft.RawEmpty = nil, nil, nil, nil
	draft.RawName = []byte{}
	want := []string{"id", "raw_label", "raw_count", "raw_rate", "raw_empty", "raw_name"}
	if names := p.Changes(draft).Names(); !slices.Equal(names, want) {
		t.Errorf("pending changes %v", names)
	}
	saved, err := p.Save(t.Context(), tx, draft)
	if err != nil {
		t.Fatal(err)
	}
	if saved.RawLabel != nil || saved.RawCount != nil || saved.RawRate != nil || saved.RawEmpty != nil || saved.RawName == nil || len(saved.RawName) != 0 {
		t.Error("BLOB defaults replaced explicit NULL or empty bytes")
	}
}

func TestNumericDefaultOverrides(t *testing.T) {
	ctx := t.Context()
	tx := sqlite.Wrap(catalogTx(t))
	p := Preferences
	draft := p.New()
	draft.ID = 778
	draft.Permissions, draft.Mask, draft.Quota, draft.Bias = 0, nil, nil, nil
	draft.Quantity, draft.Points, draft.Price, draft.Active, draft.Weight = 0, nil, nil, nil, 0
	draft.Flagged, draft.Visible, draft.Daily, draft.Featured, draft.Pinned, draft.Reviewed = false, nil, nil, nil, nil, nil
	want := []string{"id", "permissions", "mask", "quota", "bias", "quantity", "points", "price", "active", "weight", "flagged", "visible", "daily", "featured", "pinned", "reviewed"}
	if names := p.Changes(draft).Names(); !slices.Equal(names, want) {
		t.Errorf("pending changes %v", names)
	}
	saved, err := p.Save(ctx, tx, draft)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Permissions != 0 || saved.Mask != nil || saved.Quota != nil || saved.Bias != nil {
		t.Error("integer defaults replaced explicit zero or NULL")
	}
	if saved.Quantity != 0 || saved.Points != nil || saved.Price != nil || saved.Active != nil || saved.Weight != 0 {
		t.Errorf("stored quantity %d, points %v, price %v, active %v, weight %v", saved.Quantity, saved.Points, saved.Price, saved.Active, saved.Weight)
	}
	if saved.Flagged || saved.Visible != nil || saved.Daily != nil || saved.Featured != nil || saved.Pinned != nil || saved.Reviewed != nil {
		t.Error("boolean defaults replaced explicit false or NULL")
	}
}

func TestTemporalTouchKeys(t *testing.T) {
	ctx := t.Context()
	db := sqlite.Wrap(openCatalog(t))
	a := Appointments
	start := time.Now()
	end := start.Add(time.Hour).In(time.FixedZone("east", 20700))
	stamp := time.Date(2002, 3, 4, 5, 6, 7, 123456789, time.UTC)
	row, err := a.Create(ctx, db, a.StartsAt.Set(start), a.EndsAt.Set(end), a.Label.Set("first"))
	if err != nil || !start.Equal(row.StartsAt) || !end.Equal(row.EndsAt) {
		t.Fatal(row, err)
	}
	_, err = record.Transaction(ctx, db, func(tx record.Tx) (Appointment, error) {
		updated, err := a.Update(ctx, tx, row.StartsAt, row.EndsAt, 0, a.Label.Set("second"))
		if err != nil {
			return Appointment{}, err
		}
		return a.Touch(ctx, tx, start, end, updated.LockVersion, record.TouchOptions[Appointment]{Time: &stamp})
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := a.Find(ctx, db, start, end)
	if err != nil || got.Label != "second" || got.LockVersion != 2 || !got.UpdatedAt.Equal(stamp) {
		t.Fatal(got, err)
	}
	_, err = record.Transaction(ctx, db, func(tx record.Tx) (Appointment, error) {
		return record.Transaction(ctx, tx, func(child record.Tx) (Appointment, error) {
			return a.Destroy(ctx, child, got.StartsAt, got.EndsAt, 2)
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Find(ctx, db, start, end); err != sql.ErrNoRows {
		t.Fatalf("destroyed row: %v", err)
	}
}

func TestGraph(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	pool := openCatalog(t)
	pool.SetMaxOpenConns(1)
	db := sqlite.Wrap(pool)
	rows, err := record.RelationOf(People.Collection).Order(People.ID.Asc()).Preload(People.Aliases, People.Profile.Preload(Profiles.Person), People.PostsByEditor, People.PostsByAuthor).All(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Profile == nil || rows[0].Profile.Person != &rows[0] || rows[1].Profile != nil || len(rows[1].PostsByEditor) != 2 || len(rows[0].PostsByAuthor) != 1 || rows[1].PostsByEditor[0].Editor != &rows[1] {
		t.Fatal(rows)
	}
	if len(rows[0].Aliases) != 2 || len(rows[1].Aliases) != 0 {
		t.Fatal("integer parent must match both text spellings", rows)
	}
	checkPreloadRevision(t, rows[1].PostsByEditor[0])
	rooms, err := record.RelationOf(Rooms.Collection).Preload(Rooms.Subscriptions).All(ctx, db)
	if err != nil || len(rooms) != 1 || len(rooms[0].Subscriptions) != 2 {
		t.Fatal("NOCASE parent must match both binary spellings", rooms, err)
	}
	children, err := record.RelationOf(Attachments.Collection).Order(Attachments.ID.Asc()).Preload(Attachments.Asset).All(ctx, db)
	if err != nil || len(children) != 3 || children[0].Asset == nil || children[1].Asset != nil || children[0].Asset != children[2].Asset {
		t.Fatal(children, err)
	}
}

func TestParentKeyIdentity(t *testing.T) {
	ctx := t.Context()
	tx := sqlite.Wrap(catalogTx(t))
	owner := Asset{Region: "a", Digest: []byte{0, '1'}}
	attached := Assets.Attachments.For(&owner)
	if n, err := attached.Count(ctx, tx); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	owner.Digest[1] = '2'
	if n, err := attached.DeleteAll(ctx, tx); err != nil || n != 2 {
		t.Fatal("scope followed a reused key buffer", n, err)
	}
	accounts, err := record.RelationOf(Accounts.Collection).Order(Accounts.ID.Asc()).Preload(Accounts.Invoices).All(ctx, tx)
	if err != nil || len(accounts) != 2 || accounts[0].ID != "01" || len(accounts[0].Invoices) != 0 || len(accounts[1].Invoices) != 1 {
		t.Fatal(accounts, err)
	}
	// The child has integer affinity. A bare account_id = '01' would
	// delete the invoice belonging to the distinct text key '1'.
	if n, err := Accounts.Invoices.For(&accounts[0]).DeleteAll(ctx, tx); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if n, err := Accounts.Invoices.For(&accounts[1]).DeleteAll(ctx, tx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	// The parent's NOCASE comparison must include both spellings even
	// though the child's UNIQUE index considers them distinct.
	if n, err := Rooms.Subscriptions.For(&Room{ID: "Room"}).DeleteAll(ctx, tx); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	path := Users.RoomsThroughMemberships
	rows, err := record.RelationOf(Users.Collection).Order(Users.ID.Asc()).Preload(Users.Memberships, path).All(ctx, tx)
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	upper, lower := rows[0], rows[1]
	if upper.ID != "A" || len(upper.Memberships) != 0 || len(upper.RoomsThroughMemberships) != 0 || len(lower.Memberships) != 1 || len(lower.RoomsThroughMemberships) != 1 {
		t.Fatal(rows)
	}
	if n, err := Users.Memberships.For(&upper).DeleteAll(ctx, tx); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	room := lower.RoomsThroughMemberships[0]
	if room.ID != "Room" {
		t.Fatal(room)
	}
	if n, err := path.For(&upper).Count(ctx, tx); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if n, err := Users.Join(path.Join("joined")).Count(ctx, tx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if n, err := path.DeleteLinks(ctx, tx, upper, room); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if n, err := path.DeleteLinks(ctx, tx, lower, room); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestBatchKeyStorage(t *testing.T) {
	db := sqlite.Wrap(openCatalog(t))
	s := Spellings
	var ids []int64
	walk := func(row *Spelling) error {
		ids = append(ids, row.ID)
		if len(ids) > 3 {
			t.Fatal("lost cursor storage class", ids)
		}
		return nil
	}
	opts := record.BatchOptions[Spelling]{Size: 1, Order: []arel.Order[*Spelling]{s.Slug.Asc()}}
	if err := s.FindEach(t.Context(), db, opts, walk); err == nil || len(ids) != 0 {
		t.Fatal("accepted partial index")
	}
	opts.Order = []arel.Order[*Spelling]{s.Term.Asc()}
	if err := s.FindEach(t.Context(), db, opts, walk); err != nil || !slices.Equal(ids, []int64{2, 1, 3}) {
		t.Fatal(ids, err)
	}

	for _, ranges := range []bool{false, true} {
		ids = nil
		opts.UseRanges = ranges
		err := s.InBatches(t.Context(), db, opts, func(page record.Collection[Spelling]) error {
			rows, err := page.All(t.Context(), db)
			if err != nil || len(rows) != 1 {
				t.Fatal(ranges, rows, err)
			}
			return walk(&rows[0])
		})
		if err != nil || !slices.Equal(ids, []int64{2, 1, 3}) {
			t.Fatal(ranges, ids, err)
		}
	}
}

type indexDB = record.DB

func relationOf[T any](s record.Collection[T]) record.Relation[T] { return record.RelationOf(s) }

func TestNamedIndexes(t *testing.T) {
	db := sqlite.Wrap(openCatalog(t))
	testNamedIndexes(t, db)
	tx := sqlite.Wrap(catalogTx(t))
	p := Spellings
	rows, err := Spellings.UpsertAll(t.Context(), tx, []record.Row[Spelling]{{p.Term.Set("A"), p.Slug.Set("selected")}}, record.UpsertOptions[Spelling]{UniqueIndex: "spelling_binary"})
	if err != nil || len(rows) != 1 || rows[0].ID != 2 || rows[0].Slug != "selected" {
		t.Fatal(rows, err)
	}
}

// The engine evaluates defaults independently when Create omits the fields.
// Compare values and concrete storage classes, including INTEGER versus REAL.
func TestDynamicDefaults(t *testing.T) {
	ctx, tx := t.Context(), sqlite.Wrap(catalogTx(t))
	p := Samples
	draft := p.New()
	stored, err := p.Create(ctx, tx, p.ID.Set(1))
	if err != nil {
		t.Fatal(err)
	}
	draft.ID = stored.ID
	if d := p.Diff(&draft, &stored); d.Any() {
		t.Fatalf("draft disagrees with SQLite on %v", d.Names())
	}
	if *draft.Code != int64(7) || *draft.Raw != "007" || *draft.Whole != float64(2) {
		t.Fatal("lost storage class")
	}
	draft.ID, draft.Code, draft.Empty, draft.Price = 2, nil, nil, nil
	(*draft.Data).([]byte)[0] = 3
	if !p.Changes(draft).Changed(p.Data) || (*p.New().Data).([]byte)[0] != 1 {
		t.Fatal("shared binary default")
	}
	saved, err := p.Save(ctx, tx, draft)
	if err != nil || saved.Code != nil || saved.Empty != nil || saved.Price != nil || (*saved.Data).([]byte)[0] != 3 {
		t.Fatal(saved, err)
	}

	draft.ID, draft.Data = 3, nil
	if got, err := p.Save(ctx, tx, draft); err != nil || got.Data != nil {
		t.Fatal(got, err)
	}

	q := StrictSamples
	strict := q.New()
	row, err := q.Create(ctx, tx, q.ID.Set(1))
	if err != nil {
		t.Fatal(err)
	}
	strict.ID = row.ID
	if d := q.Diff(&strict, &row); d.Any() || *strict.Code != "007" {
		t.Fatalf("strict draft disagrees with SQLite on %v", d.Names())
	}
	strict.ID, strict.Code, strict.Data = 2, nil, nil
	if got, err := q.Save(ctx, tx, strict); err != nil || got.Code != nil || got.Data != nil {
		t.Fatal(got, err)
	}
}

// Copy through a nullable dynamic field. SQLite's quote distinguishes
// NULL, empty BLOB and empty text even when they all display as blank.
func TestNullableDynamicValues(t *testing.T) {
	ctx, raw := t.Context(), catalogTx(t)
	tx := sqlite.Wrap(raw)
	for _, value := range []any{[]byte{}, nil, "", []byte{0, 255}, 42, 1.25, "42"} {
		var want string
		if err := raw.QueryRowContext(ctx, "UPDATE labels SET payload=? WHERE code='a' RETURNING quote(payload)", value).Scan(&want); err != nil {
			t.Fatal(err)
		}
		src, err := Labels.Find(ctx, tx, "a")
		if err != nil || (src.Payload == nil) != (value == nil) {
			t.Fatal(want, src.Payload, err)
		}
		projected, err := record.PickNull(ctx, tx, Labels.Payload.SelectFrom(Labels.Where(Labels.Code.Eq("a"))))
		if err != nil || (projected == nil) != (value == nil) {
			t.Fatal(want, projected, err)
		}
		dst, err := Labels.Find(ctx, tx, "b")
		if err != nil {
			t.Fatal(err)
		}
		dst.Payload = src.Payload
		if !Labels.Changes(dst).Changed(Labels.Payload) {
			t.Fatal("missing change to", want)
		}
		saved, err := Labels.Save(ctx, tx, dst)
		if err != nil || Labels.Changes(saved).Any() {
			t.Fatal(want, saved, err)
		}
		var stored, rebound string
		if err := raw.QueryRowContext(ctx, "SELECT quote(payload),quote(?) FROM labels WHERE code='b'", projected).Scan(&stored, &rebound); err != nil || stored != want || rebound != want {
			t.Fatalf("want %s, saved %s, projected %s (%v)", want, stored, rebound, err)
		}
	}
}

// A rowid table can contain several NULL primary keys. Only concrete
// values can identify a row or be supplied to an exclusion predicate.
func TestNullableKey(t *testing.T) {
	ctx := t.Context()
	tx := sqlite.Wrap(catalogTx(t))
	a, err := Labels.Find(ctx, tx, "a")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := record.RelationOf(Labels.Collection).Contains(ctx, tx, a); err != nil || !ok {
		t.Errorf("membership: %t, %v", ok, err)
	}
	others := record.RelationOf(Labels.Collection).Excluding(a)
	*a.Code = "b"
	if other, err := others.Sole(ctx, tx); err != nil || other.Code == nil || *other.Code != "b" {
		t.Errorf("exclusion: %v, %v", other, err)
	}
	if _, err := record.RelationOf(Labels.Collection).Contains(ctx, tx, Label{}); err == nil {
		t.Fatal("accepted NULL membership")
	}
	if _, err := record.RelationOf(Labels.Collection).Excluding(Label{}).DeleteAll(ctx, tx); err == nil {
		t.Fatal("accepted NULL exclusion")
	}
	if err := Labels.FindEach(ctx, tx, record.BatchOptions[Label]{}, func(*Label) error {
		t.Fatal("nullable key used as cursor")
		return nil
	}); err == nil {
		t.Fatal("missing cursor error")
	}
	grouped := record.RelationOf(Labels.Collection).Where(Labels.Name.IsNull()).GroupBy(arel.ColumnOf(Labels.Code))
	if n, err := grouped.UpdateAll(ctx, tx, Labels.Name.Set("changed")); err != nil || n != 2 {
		t.Errorf("grouped write: %d, %v", n, err)
	}
	if n, err := Labels.Where(Labels.Code.IsNull(), Labels.Name.IsNull()).Count(ctx, tx); err != nil || n != 2 {
		t.Errorf("remaining anonymous rows: %d, %v", n, err)
	}
}

func TestCalendarDay(t *testing.T) {
	ctx := t.Context()
	raw := catalogTx(t)
	tx := sqlite.Wrap(raw)
	p := Visits
	at := time.Date(2025, 1, 1, 0, 30, 0, 0, time.FixedZone("east", 9*3600))
	if _, err := Holidays.Create(ctx, tx, Holidays.Day.Set(at), Holidays.Name.Set("new year")); err != nil {
		t.Fatal(err)
	}
	if holiday, err := Holidays.Find(ctx, tx, at); err != nil || holiday.Name != "new year" {
		t.Fatal(holiday, err)
	}
	if _, err := Holidays.Create(ctx, tx, Holidays.Day.Set(at.UTC()), Holidays.Name.Set("eve")); err != nil {
		t.Fatal(err)
	}
	key := Holiday{Day: at}
	if ok, err := record.RelationOf(Holidays.Collection).Contains(ctx, tx, key); err != nil || !ok {
		t.Errorf("calendar membership: %t, %v", ok, err)
	}
	if ok, err := record.RelationOf(Holidays.Collection).Order(Holidays.Day.Asc()).Limit(1).Contains(ctx, tx, key); err != nil || ok {
		t.Errorf("paged membership: %t, %v", ok, err)
	}
	if other, err := record.RelationOf(Holidays.Collection).Excluding(key).Sole(ctx, tx); err != nil || other.Name != "eve" {
		t.Errorf("calendar exclusion: %v, %v", other, err)
	}
	if rows, err := record.RelationOf(Holidays.Collection).FindMany(ctx, tx, Holidays.Key(at), Holidays.Key(at.UTC())); err != nil || len(rows) != 2 || rows[0].Name != "new year" || rows[1].Name != "eve" {
		t.Errorf("calendar keys: %v, %v", rows, err)
	}
	if err := Holidays.FindInBatches(ctx, tx, record.BatchOptions[Holiday]{}, func([]Holiday) error {
		t.Fatal("DATE accepted as an ordered cursor")
		return nil
	}); err == nil {
		t.Fatal("missing cursor error")
	}
	row, err := Visits.Create(ctx, tx, p.ID.Set(701), p.Name.Set("new year"), p.CreatedOn.Set(at), p.UpdatedOn.SetPtr(&at), p.UpdatedAt.Set(at))
	if err != nil {
		t.Fatal(err)
	}
	var day, updated, instant string
	if err := raw.QueryRowContext(ctx, "SELECT CAST(created_on AS TEXT),CAST(updated_on AS TEXT),CAST(updated_at AS TEXT) FROM visits WHERE id=701").Scan(&day, &updated, &instant); err != nil {
		t.Fatal(err)
	}
	if day != "2025-01-01" || updated != day || instant != "2024-12-31 15:30:00" {
		t.Fatal(day, updated, instant)
	}
	// Compare a holiday's day in a different row scope from the visit.
	holiday := Holidays.Where(Holidays.Name.Eq("new year"))
	holidayDay := arel.Scalar[*Visit](Holidays.Day.SelectFrom(holiday))
	visit, err := p.Where(holidayDay.Eq(at), arel.ColumnOf(p.CreatedOn).Expr().EqExpr(holidayDay)).Sole(ctx, tx)
	if err != nil || visit.ID != row.ID {
		t.Fatal(visit, err)
	}
	next := at.AddDate(0, 0, 1)
	touched, err := Visits.Touch(ctx, tx, 701, 0, record.TouchOptions[Visit]{Time: &next})
	if err != nil {
		t.Fatal(err)
	}
	found, err := p.Where(p.CreatedOn.Eq(row.CreatedOn), p.CreatedOn.In(at), p.UpdatedOn.Between(next, next), p.UpdatedOn.Eq(touched.UpdatedOn), p.UpdatedAt.Eq(next)).All(ctx, tx)
	if err != nil || len(found) != 1 || found[0].ID != 701 {
		t.Fatal(found, err)
	}
}

// Rails t.timestamps and t.datetime :seen_at, precision: 3, written with
// 123456789 nanoseconds. SQLite itself does not enforce the precision.
func TestRailsTimestampColumns(t *testing.T) {
	ctx := t.Context()
	raw := catalogTx(t)
	tx := sqlite.Wrap(raw)
	if _, err := raw.ExecContext(ctx, `INSERT INTO readings VALUES (1,1,'2025-01-02 03:04:05.123456','2025-01-02 03:04:05.123456','2025-01-02 03:04:05.123000')`); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2025, 1, 2, 3, 4, 5, 123456000, time.UTC)
	row, err := Readings.Find(ctx, tx, 1)
	if err != nil || !row.CreatedAt.Equal(at) || !row.UpdatedAt.Equal(at) || row.SeenAt == nil || !row.SeenAt.Equal(at.Truncate(time.Millisecond)) {
		t.Fatal(row, err)
	}
	person, err := record.RelationOf(People.Collection).Preload(People.Readings).Where(People.ID.Eq(1)).Sole(ctx, tx)
	if err != nil || len(person.Readings) != 1 || !person.Readings[0].CreatedAt.Equal(at) {
		t.Fatal(person, err)
	}
	stamp, err := record.Pick(ctx, tx, arel.ColumnOf(Readings.CreatedAt).Expr().Max().SelectFrom(Readings))
	if err != nil || !stamp.Equal(at) {
		t.Fatal(stamp, err)
	}
	row.SeenAt = nil
	saved, err := Readings.Save(ctx, tx, row)
	if err != nil || saved.SeenAt != nil || !saved.CreatedAt.Equal(at) {
		t.Fatal(saved, err)
	}
	inserted, err := Readings.Save(ctx, tx, Readings.New())
	if err != nil || inserted.CreatedAt.IsZero() || !inserted.UpdatedAt.Equal(inserted.CreatedAt) || inserted.SeenAt != nil {
		t.Fatal(inserted, err)
	}
	if _, err := raw.ExecContext(ctx, "UPDATE readings SET seen_at='bad' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if _, err = Readings.All(ctx, tx); err == nil {
		t.Fatal("accepted malformed timestamp")
	}
}

// Binding time.Now directly through database/sql yields
// modernc's default time.Time.String representation, including m=.
func TestDriverTimestampColumns(t *testing.T) {
	ctx := t.Context()
	raw := catalogTx(t)
	tx := sqlite.Wrap(raw)
	at := time.Now()
	if _, err := raw.ExecContext(ctx, "INSERT INTO readings VALUES (1,1,?,?,?)", at, at, at); err != nil {
		t.Fatal(err)
	}
	row, err := Readings.Find(ctx, tx, 1)
	if err != nil || !row.CreatedAt.Equal(at) || row.SeenAt == nil || !row.SeenAt.Equal(at) {
		t.Fatal(row, err)
	}
	stamp, err := record.Pick(ctx, tx, arel.ColumnOf(Readings.UpdatedAt).Expr().Max().SelectFrom(Readings))
	if err != nil || !stamp.Equal(at) {
		t.Fatal(stamp, err)
	}
}
