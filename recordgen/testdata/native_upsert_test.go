package models

import (
	"encoding/json"
	"math"
	"net"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func testProductDiff(t *testing.T, conn *pgx.Conn) {
	ctx := t.Context()
	raw, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Rollback(ctx)
	tx := pg.Wrap(raw)
	p := Products
	at := time.Date(2025, 11, 2, 1, 30, 0, 0, time.FixedZone("EST", -5*3600))
	// Use an explicit key so this transaction cannot advance the sequence
	// used by the other generated product tests.
	point := pgtype.Point{P: pgtype.Vec2{X: math.NaN(), Y: 4}, Valid: true}
	outline := pgtype.Polygon{P: []pgtype.Vec2{{X: 1, Y: 2}, point.P, {X: 3, Y: 4}}, Valid: true}
	a, err := Products.Create(ctx, tx, p.ID.Set(8000), p.Quality.Set(float32(math.NaN())),
		p.Location.Set(point), p.Outline.Set(outline), p.Stops.Set([]pgtype.Point{point, {}}),
		p.Measurements.Set([]float64{1, math.NaN()}), p.ObservedAt.Set([]time.Time{at}))
	if err != nil {
		t.Fatal(err)
	}
	b, err := Products.Find(ctx, tx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	checkCalendarArrays(t, tx, b)
	checkTimestampChanges(t, tx)
	draft := p.New()
	if draft.BeforeEpoch == nil || draft.AfterEpoch == nil || b.BeforeEpoch == nil || b.AfterEpoch == nil ||
		!draft.BeforeEpoch.Equal(*b.BeforeEpoch) || !draft.AfterEpoch.Equal(*b.AfterEpoch) || draft.CreatedAt != nil {
		t.Fatal("timestamp precision or computed default", draft, b)
	}
	(*b.ObservedAt)[0] = at
	// The second element is SQL NULL. pgx ignores its coordinate payload.
	(*b.Stops)[1].P = point.P
	if d := Products.Diff(&a, &b); d.Any() {
		t.Fatal("false changes", d.Names())
	}
	unchanged, err := p.Save(ctx, tx, b)
	if err != nil || !unchanged.UpdatedAt.Equal(a.UpdatedAt) {
		t.Fatal("unchanged save wrote to database", err)
	}
	b.Outline.P[0].Y++
	(*b.Stops)[0].P.Y++
	(*b.Measurements)[0]++
	b.Quality = nil
	(*b.ObservedAt)[0] = at.Add(time.Hour)
	d := Products.Diff(&a, &b)
	if !slices.Equal(d.Names(), []string{"outline", "stops", "quality", "measurements", "observed_at"}) {
		t.Fatal(d.Names())
	}
	if b.revision == nil || !slices.Equal(p.Changes(b).Names(), d.Names()) {
		t.Fatal("array revision aliased mutable scan data")
	}
	saved, err := p.Save(ctx, tx, b)
	if err != nil || saved.Quality != nil || (*saved.Measurements)[0] != 2 || !(*saved.ObservedAt)[0].Equal(at.Add(time.Hour)) || p.Changes(saved).Any() {
		t.Fatal(saved, err)
	}
	if saved.Outline.P[0].Y != 3 || (*saved.Stops)[0].P.Y != 5 || !math.IsNaN(saved.Location.P.X) {
		t.Fatal("lost geometry changes")
	}
	original, ok := p.Original(b)
	if !ok || original.revision != nil || !d.Changed(p.Measurements) || (*original.Measurements)[0] != 1 || (*b.Measurements)[0] != 2 {
		t.Fatal(original, ok)
	}
	(*original.Measurements)[0] = 9
	original.Outline.P[0].Y = 8
	again, ok := p.Original(b)
	// Only the non-key computed column is absent from the revision.
	if names := p.Diff(&a, &again).Names(); !ok || again.Doubled != nil || !slices.Equal(names, []string{"doubled"}) {
		t.Fatal("unexpected original differences", names)
	}
}

// Each transaction starts with the table's fixed timestamp default.
// A conflict may advance it only on the third write.
func testNativeUpserts(t *testing.T, conn *pgx.Conn) {
	ctx := t.Context()
	baseline := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	p := Products
	a, b := json.RawMessage("[1]"), json.RawMessage("[ 1 ]")
	point := pgtype.Point{P: pgtype.Vec2{X: 1, Y: 2}, Valid: true}
	poly := pgtype.Polygon{P: []pgtype.Vec2{{X: 1}, {Y: 1}, {}}, Valid: true}
	// Native equality can compare size, use a tolerance or treat scaled
	// line coefficients as equivalent. The stored coordinates still changed.
	points := [2]pgtype.Vec2{{}, {X: 2, Y: 2}}
	moved := [2]pgtype.Vec2{{X: 1, Y: 1}, {X: 3, Y: 3}}
	path := pgtype.Path{P: points[:], Valid: true}
	other := pgtype.Path{P: moved[:], Valid: true}
	box := pgtype.Box{P: points, Valid: true}
	circle := pgtype.Circle{R: 2, Valid: true}
	segment := pgtype.Lseg{P: points, Valid: true}
	nearby := segment
	nearby.P[1].Y += 1e-8
	line := pgtype.Line{A: 1, B: 2, C: 3, Valid: true}
	for _, tc := range []struct {
		name                   string
		initial, same, changed record.Assignment[Product]
	}{
		{"json", p.Doc.Set(a), p.Doc.Set(a), p.Doc.Set(b)},
		{"xml", p.Markup.Set("<a/>"), p.Markup.Set("<a/>"), p.Markup.Set("<b/>")},
		{"point", p.Location.Null(), p.Location.Null(), p.Location.Set(point)},
		{"polygon", p.Outline.Set(poly), p.Outline.Set(poly), p.Outline.Null()},
		{"path", p.Route.Set(path), p.Route.Set(path), p.Route.Set(other)},
		{"path array", p.Routes.Set([]pgtype.Path{path}), p.Routes.Set([]pgtype.Path{path}), p.Routes.Set([]pgtype.Path{other})},
		{"box", p.Bounds.Set(box), p.Bounds.Set(box), p.Bounds.Set(pgtype.Box{P: moved, Valid: true})},
		{"circle", p.Disk.Set(circle), p.Disk.Set(circle), p.Disk.Set(pgtype.Circle{P: moved[0], R: 2, Valid: true})},
		{"segment", p.Segment.Set(segment), p.Segment.Set(segment), p.Segment.Set(nearby)},
		{"line", p.Axis.Set(line), p.Axis.Set(line), p.Axis.Set(pgtype.Line{A: 2, B: 4, C: 6, Valid: true})},
		{"json array", p.Samples.Set([]json.RawMessage{a}), p.Samples.Set([]json.RawMessage{a}), p.Samples.Set([]json.RawMessage{b})},
		{"jsonb", p.Data.Set(a), p.Data.Set(b), p.Data.Set(json.RawMessage("[2]"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := conn.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer raw.Rollback(ctx)
			tx := pg.Wrap(raw)
			for i, field := range []record.Assignment[Product]{tc.initial, tc.same, tc.changed} {
				rows, err := Products.UpsertAll(ctx, tx, []record.Row[Product]{{p.ID.Set(5000), field}}, record.UpsertOptions[Product]{})
				if err != nil {
					t.Fatal(i, err)
				}
				if len(rows) != 1 {
					t.Fatal(i, rows)
				}
				r := rows[0]
				if r.Samples != nil {
					(*r.Samples)[0][0] = '!'
					if (*r.revision.Samples)[0][0] != '[' {
						t.Fatal("JSON array revision aliases scanned bytes")
					}
				}
				if r.Outline != nil {
					r.Outline.P[0].X++
					if r.revision.Outline.P[0].X != 1 {
						t.Fatal("polygon revision aliases scanned coordinates")
					}
				}
				stamp := rows[0].UpdatedAt
				if i < 2 && !stamp.Equal(baseline) || i == 2 && !stamp.After(baseline) {
					t.Fatalf("write %d: unexpected timestamp %v", i, stamp)
				}
			}
		})
	}
}

func testCitext(t *testing.T, conn *pgx.Conn) {
	ctx := t.Context()
	raw, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Rollback(ctx)
	tx := pg.Wrap(raw)
	// RegisterTypes ran before the extension schema was visible. Make its
	// operators visible for native case-insensitive comparisons.
	if _, err := tx.Exec(ctx, `SET LOCAL search_path = "NativeText", public`); err != nil {
		t.Fatal(err)
	}
	p := Subscribers
	draft := p.New()
	if !slices.Equal(draft.Aliases, []string{"AdA", "RoSe"}) {
		t.Fatal("citext defaults", draft)
	}
	draft.Address = "Ada@Example.org"
	draft.Aliases = []string{"Ada", "A, B"}
	saved, err := p.Save(ctx, tx, draft)
	if err != nil {
		t.Fatal(err)
	}
	found, err := p.Where(p.Address.Eq("ada@example.org"), p.Aliases.ContainsAll([]string{"ada"})).Sole(ctx, tx)
	if err != nil || found.ID != saved.ID || found.Address != draft.Address || !slices.Equal(found.Aliases, draft.Aliases) {
		t.Fatal(found, err)
	}
	// A user enum named int4 cannot be incremented like pg_catalog.int4.
	if found.LockVersion != Int4Draft {
		t.Fatal(found.LockVersion)
	}
	found.LockVersion = Int4Active
	found.Aliases[0] = "AdA"
	edited, err := p.Save(ctx, tx, *found)
	if err != nil || edited.Aliases[0] != "AdA" || edited.LockVersion != Int4Active {
		t.Fatal(edited, err)
	}
	if _, err := p.Update(ctx, tx, found.ID, p.Address.Set("invalid")); !pg.Constraint(err, pg.CheckViolation, "email_format") {
		t.Fatal("domain check missing", err)
	}
}

// Mirrors Active Record's PostgreSQL xml_test.rb on a generated model.
func testXML(t *testing.T, conn *pgx.Conn) {
	ctx := t.Context()
	raw, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Rollback(ctx)
	tx := pg.Wrap(raw)
	p := Products
	row, err := p.Create(ctx, tx, p.ID.Set(8001), p.Markup.Null())
	if err != nil || row.Markup != nil {
		t.Fatal(row, err)
	}
	payload := "<foo>bar</foo>"
	row.Markup = &payload
	saved, err := p.Save(ctx, tx, row)
	if err != nil || saved.Markup == nil || *saved.Markup != payload {
		t.Fatal(saved, err)
	}
	scope := p.Where(p.ID.Eq(row.ID), p.Markup.IsNotNull())
	got, err := record.Pick(ctx, tx, p.Markup.SelectFrom(scope))
	if err != nil || got != payload {
		t.Fatal(got, err)
	}
	const updated = "<bar>baz</bar>"
	if n, err := scope.UpdateAll(ctx, tx, p.Markup.Set(updated)); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	reloaded, err := p.Find(ctx, tx, row.ID)
	if err != nil || reloaded.Markup == nil || *reloaded.Markup != updated {
		t.Fatal(reloaded, err)
	}
}

// Compare each generated default to PostgreSQL's evaluation of the
// omitted column. Clearing an optional default must send SQL NULL.
func testEnumDefaults(t *testing.T, conn *pgx.Conn) {
	ctx := t.Context()
	raw, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Rollback(ctx)
	tx := pg.Wrap(raw)
	p := Products
	draft := p.New()
	stored, err := p.Create(ctx, tx, p.ID.Set(8011))
	if err != nil {
		t.Fatal(err)
	}
	if draft.State == nil || *draft.State != StateInProgress || draft.Priority == nil || *draft.Priority != OrderFirst ||
		draft.Greeting == nil || *draft.Greeting != "O'Connor" || Subscribers.New().LockVersion != Int4Draft {
		t.Fatal("missing enum defaults", draft, Subscribers.New())
	}
	diff := p.Diff(&draft, &stored)
	if diff.Changed(p.Visibility) || diff.Changed(p.State) || diff.Changed(p.Priority) || diff.Changed(p.Greeting) {
		t.Fatal("database disagrees with New", diff.Names())
	}
	draft.ID = 8012
	*draft.State = StateLive
	draft.Greeting = nil
	fresh := p.New()
	if *fresh.State != StateInProgress || *draft.revision.State != StateInProgress {
		t.Fatal("mutable enum pointer shared across drafts or revisions")
	}
	saved, err := p.Save(ctx, tx, draft)
	if err != nil || saved.Greeting != nil || saved.State == nil || *saved.State != StateLive || saved.Priority == nil || *saved.Priority != OrderFirst {
		t.Fatal(saved, err)
	}
}

func testDecimalDefaults(t *testing.T, conn *pgx.Conn) {
	ctx := t.Context()
	raw, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Rollback(ctx)
	tx := pg.Wrap(raw)
	p := Products
	draft := p.New()
	stored, err := p.Create(ctx, tx, p.ID.Set(8013))
	if err != nil {
		t.Fatal(err)
	}
	diff := p.Diff(&draft, &stored)
	if diff.Changed(p.AdjustmentUnits) || diff.Changed(p.WholeUnits) || diff.Changed(p.BulkUnits) {
		t.Fatal("integer defaults differ from PostgreSQL", diff.Names())
	}
	if diff.Changed(p.Ratio) || diff.Changed(p.Fee) || diff.Changed(p.PackSize) || diff.Changed(p.Amount) || diff.Changed(p.Cost) {
		t.Fatal("decimal defaults differ from PostgreSQL", diff.Names())
	}
	if diff.Changed(p.Sale) || diff.Changed(p.Rebate) || diff.Changed(p.Deadline) {
		t.Fatal("domain defaults differ from PostgreSQL", diff.Names())
	}
	if draft.Ratio.Int.String() != "314159265358979323846" || draft.Ratio.Exp != -20 {
		t.Fatal("lost decimal precision", draft.Ratio)
	}
	draft.ID = 8014
	draft.AdjustmentUnits, draft.WholeUnits = nil, 0
	draft.Ratio = nil
	draft.Amount.Int.SetInt64(0)
	draft.Fee.Int.SetInt64(-111)
	if draft.revision.Amount.Int.Int64() != 278 || p.New().Fee.Int.Int64() != -1235 {
		t.Fatal("decimal edits leaked to another draft or revision")
	}
	saved, err := p.Save(ctx, tx, draft)
	if err != nil || saved.AdjustmentUnits != nil || saved.WholeUnits != 0 || saved.BulkUnits == nil || *saved.BulkUnits != 9007199254740993 {
		t.Fatal("lost integer edits or bigint precision", saved, err)
	}
	if saved.Ratio != nil || saved.Amount.Int.Sign() != 0 || saved.Fee.Int.Int64() != -111 ||
		saved.PackSize.Int.Int64() != 15 || saved.PackSize.Exp != 1 {
		t.Fatal(saved, err)
	}
}

func testArrayDefaults(t *testing.T, conn *pgx.Conn) {
	ctx := t.Context()
	raw, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Rollback(ctx)
	tx := pg.Wrap(raw)
	p := Products
	draft := p.New()
	stored, err := p.Create(ctx, tx, p.ID.Set(8015))
	if err != nil {
		t.Fatal(err)
	}
	diff := p.Diff(&draft, &stored)
	if diff.Changed(p.Score) || diff.Changed(p.Names) || diff.Changed(p.Snippets) || diff.Changed(p.Decimals) || diff.Changed(p.Phases) || diff.Changed(p.Rates) {
		t.Fatal("array defaults differ from PostgreSQL", diff.Names())
	}
	if diff.Changed(p.Chunks) || draft.Chunks == nil || string((*draft.Chunks)[0]) != "\x00\xff" || (*draft.Chunks)[1] == nil {
		t.Fatal("binary array defaults", draft.Chunks, stored.Chunks)
	}
	if !slices.Equal(draft.Score, []int32{4, 4, 2}) || draft.Snippets == nil || *draft.Snippets == nil {
		t.Fatal("expected ordered scores and a non-null empty array")
	}
	if diff.Changed(p.Rankings) || diff.Changed(p.Labels) || diff.Changed(p.Choices) || diff.Changed(p.Costs) {
		t.Fatal("array constructors differ from PostgreSQL", diff.Names())
	}
	if diff.Changed(p.ShortLabel) || diff.Changed(p.ShortLabels) || diff.Changed(p.ShortCodes) {
		t.Fatal("varchar defaults differ from PostgreSQL", diff.Names())
	}
	if draft.Badge != "é   " || diff.Changed(p.Badge) || diff.Changed(p.Code) || diff.Changed(p.Zones) || diff.Changed(p.Marks) || diff.Changed(p.Banner) {
		t.Fatal("bpchar defaults differ from PostgreSQL", diff.Names())
	}
	draft.Badge = ""
	draft.Code = nil
	draft.Zones = nil
	if draft.Schedules != nil || stored.Schedules == nil {
		t.Fatal("computed array must come from the database")
	}
	draft.Rankings = nil
	(*draft.Labels)[2] = "revised"
	draft.ID = 8016
	draft.Score[1] = 0
	(*draft.Names)[0] = "edited"
	(*draft.Rates)[0].Int.SetInt64(0)
	draft.Snippets = nil
	for _, row := range []Product{*draft.revision, p.New()} {
		if row.Score[1] != 4 || (*row.Names)[0] != "foo" || (*row.Rates)[0].Int.Int64() != 279 {
			t.Fatal("array edits escaped draft")
		}
	}
	saved, err := p.Save(ctx, tx, draft)
	if err != nil || saved.Snippets != nil || saved.Score[1] != 0 || (*saved.Names)[0] != "edited" {
		t.Fatal(saved, err)
	}
	if saved.Rankings != nil || (*saved.Labels)[2] != "revised" || (*draft.revision.Labels)[2] != "x,y" {
		t.Fatal("array constructor edits")
	}
	if saved.Badge != "    " || saved.Code != nil || saved.Zones != nil {
		t.Fatal("lost explicit blank or NULL over bpchar defaults")
	}
}

func testJSONDefaults(t *testing.T, conn *pgx.Conn) {
	ctx := t.Context()
	raw, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Rollback(ctx)
	tx := pg.Wrap(raw)
	p := Products
	draft := p.New()
	stored, err := p.Create(ctx, tx, p.ID.Set(8017))
	if err != nil {
		t.Fatal(err)
	}
	diff := p.Diff(&draft, &stored)
	if diff.Changed(p.Permissions) || diff.Changed(p.WithDefaults) || diff.Changed(p.Payload) || diff.Changed(p.Objects) || diff.Changed(p.Required) || diff.Changed(p.Optional) {
		t.Fatal("JSON defaults differ from PostgreSQL", diff.Names())
	}
	if draft.Optional != nil || string(draft.Required) != "null" || string(draft.Payload) != "{}" || string((*draft.Objects)[1]) != "null" {
		t.Fatal("JSON null or empty object", draft)
	}
	draft.ID = 8018
	draft.Permissions = nil
	(*draft.WithDefaults)[2] = 'L'
	(*draft.Objects)[0][2] = 'K'
	for _, row := range []Product{*draft.revision, p.New()} {
		if string(*row.WithDefaults) != `{"list": []}` || string((*row.Objects)[0]) != `{"key":"O'Connor"}` {
			t.Fatal("JSON edits escaped draft")
		}
	}
	saved, err := p.Save(ctx, tx, draft)
	if err != nil || saved.Permissions != nil || string(*saved.WithDefaults) != `{"List": []}` || string((*saved.Objects)[0]) != `{"Key":"O'Connor"}` {
		t.Fatal(saved, err)
	}
	explicit, err := p.Create(ctx, tx, p.ID.Set(8019), p.Optional.Null())
	if err != nil {
		t.Fatal(err)
	}
	var cleared, kept, forced bool
	err = raw.QueryRow(ctx, `SELECT s.permissions IS NULL, s.optional = 'null'::jsonb, e.optional IS NULL
 FROM records.products s, records.products e WHERE s.id=$1 AND e.id=$2`, saved.ID, explicit.ID).Scan(&cleared, &kept, &forced)
	if err != nil || !cleared || !kept || !forced {
		t.Fatal(cleared, kept, forced, err)
	}
}

func testFloatDefaults(t *testing.T, conn *pgx.Conn) {
	p := Products
	ctx := t.Context()
	raw, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Rollback(ctx)
	tx := pg.Wrap(raw)
	draft := p.New()
	stored, err := p.Create(ctx, tx, p.ID.Set(8020))
	if err != nil {
		t.Fatal(err)
	}
	diff := p.Diff(&draft, &stored)
	if diff.Changed(p.Positive) || diff.Changed(p.Missing) || diff.Changed(p.SamplesFloat) || !math.Signbit(*draft.NegativeZero) || !math.Signbit(*stored.NegativeZero) {
		t.Fatal("float defaults differ", diff.Names())
	}
	draft.ID = 8021
	draft.Missing = 0
	draft.Positive = nil
	(*draft.SamplesFloat)[0] = 1
	saved, err := p.Save(ctx, tx, draft)
	if err != nil || saved.Positive != nil || saved.Missing != 0 || (*saved.SamplesFloat)[0] != 1 || !math.IsNaN(float64((*draft.revision.SamplesFloat)[0])) {
		t.Fatal(saved, err)
	}
}

func testUUIDDefaults(t *testing.T, conn *pgx.Conn) {
	ctx := t.Context()
	raw, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Rollback(ctx)
	tx := pg.Wrap(raw)
	draft := Tokens.New()
	first, err := Tokens.Save(ctx, tx, draft)
	if err != nil {
		t.Fatal(err)
	}
	if draft.ID.Valid || !first.ID.Valid || first.Owner != (pgtype.UUID{Valid: true}) || first.Reference == nil || first.Reference.String() != "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11" {
		t.Fatal("UUID generation", draft, first)
	}
	if names := Tokens.Diff(&draft, &first).Names(); !slices.Equal(names, []string{"id"}) {
		t.Fatal("unexpected default changes", names)
	}
	draft.Reference = nil
	(*draft.Related)[0] = first.ID
	second, err := Tokens.Save(ctx, tx, draft)
	if err != nil || !second.ID.Valid || second.ID == first.ID || second.Reference != nil || (*second.Related)[0] != first.ID || (*Tokens.New().Related)[0] != *first.Reference {
		t.Fatal("UUID draft edits", second, err)
	}
	second.Owner = first.ID
	if _, err := Tokens.Save(ctx, tx, second); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Tokens.Find(ctx, tx, second.ID)
	if err != nil || reloaded.Owner != first.ID || reloaded.Reference != nil {
		t.Fatal(reloaded, err)
	}
}

// Compare New with the server's own DEFAULT values, including both
// occurrences of the same local hour and precision ties around 2000.
func checkCalendarArrays(t *testing.T, tx record.DB, stored Product) {
	t.Helper()
	draft := Products.New()
	if stored.Days == nil || stored.Starts == nil || stored.Moments == nil ||
		draft.Days == nil || draft.Starts == nil || draft.Moments == nil ||
		!slices.EqualFunc(*draft.Days, *stored.Days, time.Time.Equal) ||
		!slices.EqualFunc(*draft.Starts, *stored.Starts, time.Time.Equal) ||
		!slices.EqualFunc(*draft.Moments, *stored.Moments, time.Time.Equal) {
		t.Fatal("calendar array defaults differ from PostgreSQL")
	}
	if (*draft.Moments)[1].Sub((*draft.Moments)[0]) != time.Hour {
		t.Fatal("lost offset in repeated hour")
	}
	day := (*draft.Days)[0]
	(*draft.Days)[0] = day.Add(time.Hour)
	if Products.Diff(&stored, &draft).Changed(Products.Days) {
		t.Error("time of day changed date array")
	}
	(*draft.Days)[0] = day.In(time.FixedZone("west", -5*3600))
	if !Products.Diff(&stored, &draft).Changed(Products.Days) {
		t.Error("lost previous day in date array")
	}
	draft.ID = 8024
	moved, err := Products.Save(t.Context(), tx, draft)
	if err != nil || moved.Days == nil || len(*moved.Days) != 2 || (*moved.Days)[0].Format(time.DateOnly) != "2024-02-28" {
		t.Fatal("lost date array write", err)
	}
	draft.ID = 8023
	draft.Days = nil
	(*draft.Starts)[0] = (*draft.Starts)[1]
	saved, err := Products.Save(t.Context(), tx, draft)
	if err != nil || saved.Days != nil || saved.Starts == nil || !(*saved.Starts)[0].Equal((*stored.Starts)[1]) {
		t.Fatal("calendar array draft changes", err)
	}
}

// Let pgx encode the proposed values directly, then check that Save
// reaches the same result and Diff reports each actual storage change.
func checkTimestampChanges(t *testing.T, tx record.DB) {
	t.Helper()
	ctx := t.Context()
	p := Products
	start := time.Date(2024, 11, 3, 5, 30, 0, 123000000, time.UTC)
	west := time.FixedZone("west", -4*3600)
	create := func(id int64, at time.Time) Product {
		row, err := p.Create(ctx, tx, p.ID.Set(id), p.BeforeEpoch.Set(at),
			p.Starts.Set([]time.Time{at}), p.Moments.Set([]time.Time{at}))
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	for i, at := range []time.Time{start.In(west), start.Add(4 * time.Hour).In(west)} {
		id := int64(8025 + 2*i)
		row, want := create(id, start), create(id+1, at)
		wallChanged := !row.BeforeEpoch.Equal(*want.BeforeEpoch)
		instantChanged := !(*row.Moments)[0].Equal((*want.Moments)[0])
		if wallChanged == instantChanged {
			t.Fatal("test must distinguish the two timestamp types")
		}
		row.BeforeEpoch = &at
		(*row.Starts)[0], (*row.Moments)[0] = at, at
		delta := p.Diff(row.revision, &row)
		if delta.Changed(p.BeforeEpoch) != wallChanged || delta.Changed(p.Starts) != wallChanged || delta.Changed(p.Moments) != instantChanged {
			t.Errorf("at %v, changes %v, want wall=%t instant=%t", at, delta.Names(), wallChanged, instantChanged)
		}
		got, err := p.Save(ctx, tx, row)
		if err != nil || !got.BeforeEpoch.Equal(*want.BeforeEpoch) || !slices.EqualFunc(*got.Starts, *want.Starts, time.Time.Equal) || !slices.EqualFunc(*got.Moments, *want.Moments, time.Time.Equal) {
			t.Errorf("Save differs from direct pgx write for %v: %v", at, err)
		}
	}
}

// Exercise the mutable values, quoted keys and NULL distinctions in
// Active Record's PostgreSQL hstore_test.rb through a generated table.
func testHstore(t *testing.T, conn *pgx.Conn) {
	ctx := t.Context()
	raw, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Rollback(ctx)
	tx := pg.Wrap(raw)
	if _, err = tx.Exec(ctx, `SET LOCAL search_path = "NativeText", public`); err != nil {
		t.Fatal(err)
	}
	p := Profiles
	draft := p.New()
	if draft.Settings["language"] == nil || *draft.Settings["language"] != "en" || draft.Payload == nil || len(*draft.Payload) != 1 || *(*draft.Payload)[0]["key"] != "NULL" {
		t.Fatal("missing defaults", draft)
	}
	row, err := p.Save(ctx, tx, draft)
	draft.ID = row.ID
	if err != nil || row.Tags != nil || p.Diff(&draft, &row).Any() {
		t.Fatal(row, err)
	}
	if v, ok := row.Settings["tz"]; !ok || v != nil {
		t.Fatal(row.Settings)
	}
	*row.Settings["language"] = "fr"
	delete(row.Settings, "tz")
	*(*row.Payload)[0]["key"] = "edited"
	key, value := "a, \"b\" => \\", "c\n{d}"
	row.Tags = &pgtype.Hstore{key: &value, "empty": nil, "other": &value}
	if got := p.Diff(row.revision, &row).Names(); !slices.Equal(got, []string{"settings", "tags", "payload"}) || *row.revision.Settings["language"] != "en" || *p.New().Settings["language"] != "en" {
		t.Fatal(got, row.revision)
	}
	saved, err := p.Save(ctx, tx, row)
	if err != nil || p.Diff(&row, &saved).Any() {
		t.Fatal(saved, err)
	}
	found, err := p.Where(p.Tags.Eq(*row.Tags)).Sole(ctx, tx)
	if err != nil || found.ID != row.ID || *(*found.Tags)[key] != value || *(*found.Payload)[0]["key"] != "edited" {
		t.Fatal(found, err)
	}
	*(*found.Tags)["other"] = "changed"
	original := *found.revision.Tags
	if *original["other"] != value || original["other"] == original[key] || *(*found.Tags)[key] != value || !p.Diff(found.revision, found).Any() {
		t.Fatal("aliased map values", found.Tags, original)
	}
	found.Tags = &pgtype.Hstore{}
	saved, err = p.Save(ctx, tx, *found)
	if err != nil || saved.Tags == nil || *saved.Tags == nil || len(*saved.Tags) != 0 {
		t.Fatal(saved, err)
	}
	saved.Tags = nil
	cleared, err := p.Save(ctx, tx, saved)
	if err != nil || cleared.Tags != nil {
		t.Fatal(cleared, err)
	}
}

// Rails network_test.rb covers prefix-only changes and MAC case folding.
// PostgreSQL also retains host bits in inet and expands EUI-48 to EUI-64.
func testNetworks(t *testing.T, conn *pgx.Conn) {
	ctx := t.Context()
	raw, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Rollback(ctx)
	tx := pg.Wrap(raw)
	p := Workstations
	draft := p.New()
	if draft.Host == nil || draft.Host.String() != "192.168.1.1/32" || draft.Network == nil || draft.Network.String() != "192.168.1.0/24" ||
		draft.Hardware == nil || draft.Hardware.String() != "ff:ff:ff:ff:ff:ff" || draft.Peer.String() != "00:01:02:ff:fe:03:04:05" ||
		len(draft.Hosts) != 2 || draft.Hosts[0].String() != "2001:db8::1234/64" || draft.Hosts[1].String() != "::ffff:192.0.2.1/128" {
		t.Fatal("defaults", draft)
	}
	row, err := p.Save(ctx, tx, draft)
	draft.ID = row.ID
	if err != nil || p.Diff(&draft, &row).Any() {
		t.Fatal("defaults differ", p.Diff(&draft, &row).Names(), err)
	}
	upper, err := net.ParseMAC("FF:FF:FF:FF:FF:FF")
	if err != nil {
		t.Fatal(err)
	}
	copy(*row.Hardware, upper)
	if p.Diff(row.revision, &row).Any() {
		t.Fatal("case changed address")
	}
	*row.Network = netip.MustParsePrefix("192.168.1.0/25")
	if got := p.Diff(row.revision, &row).Names(); !slices.Equal(got, []string{"network"}) {
		t.Fatal(got)
	}
	(*row.Hardware)[0] = 0xab
	row.Peer[7]++
	row.Cards[0][2]++
	row.Peers[0][5]++
	*row.Host = netip.MustParsePrefix("172.16.1.254/24")
	if got := p.Diff(row.revision, &row).Names(); !slices.Equal(got, []string{"host", "network", "hardware", "peer", "cards", "peers"}) {
		t.Fatal(got)
	}
	if _, err = p.Save(ctx, tx, row); err != nil {
		t.Fatal(err)
	}
	found, err := p.Where(p.Host.Eq(*row.Host), p.Hardware.Eq(*row.Hardware), p.Peers.Contains(row.Peers[0])).Sole(ctx, tx)
	if err != nil || p.Diff(&row, found).Any() {
		t.Fatal(found, err)
	}
	found.Hardware = nil
	found.Host = nil
	saved, err := p.Save(ctx, tx, *found)
	if err != nil || saved.Host != nil || saved.Hardware != nil {
		t.Fatal(saved, err)
	}
	// A visitor owns its row. Mutating the last address on each page
	// must not change the cursor the next query uses.
	if _, err := p.Save(ctx, tx, p.New()); err != nil {
		t.Fatal(err)
	}
	opts := record.BatchOptions[Workstation]{Size: 1, Order: []arel.Order[*Workstation]{p.Peer.Asc(), p.ID.Asc()}}
	var seen []byte
	err = p.FindEach(ctx, tx, opts, func(r *Workstation) error {
		seen = append(seen, r.Peer[7])
		r.Peer[7] = 255
		return nil
	})
	if err != nil || !slices.Equal(seen, []byte{5, 6}) {
		t.Fatal("address cursor", seen, err)
	}
}

// Load and query an ltree without making its extension schema visible
// to the client. The database owns path syntax and matching rules.
func testLtree(t *testing.T, conn *pgx.Conn) {
	ctx := t.Context()
	raw, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Rollback(ctx)
	tx := pg.Wrap(raw)
	p := Topics
	root := p.New()
	if root.Path != "Top" || !slices.Equal(root.Aliases, []string{"Top.One", "Top.Two"}) {
		t.Fatal(root)
	}
	for _, path := range []string{"Top", "Top.Red", "Top.Red.Berry", "Top.Reddish", "Top.Blue", "1.2.3.4"} {
		draft := p.New()
		draft.Path = path
		row, err := p.Save(ctx, tx, draft)
		if err != nil || row.Path != path || row.Previous != nil {
			t.Fatal(path, row, err)
		}
	}
	rows, err := Subtree("Top.Red").Order(p.ID.Asc()).All(ctx, tx)
	if err != nil || len(rows) != 2 || rows[0].Path != "Top.Red" || rows[1].Path != "Top.Red.Berry" {
		t.Fatal(rows, err)
	}
	berry, err := MatchingTopics("Top.*.Berry").Sole(ctx, tx)
	if err != nil || berry.ID != rows[1].ID {
		t.Fatal(berry, err)
	}
	berry.Previous = &rows[1].Path
	berry.Path = "Top.Blue.Berry"
	berry.Aliases[0] = "Top.Berry"
	saved, err := p.Save(ctx, tx, *berry)
	if err != nil || saved.Previous == nil || *saved.Previous != "Top.Red.Berry" || saved.Aliases[0] != "Top.Berry" {
		t.Fatal(saved, err)
	}
	// Unqualified operators and ordering need the extension in search_path.
	if _, err = tx.Exec(ctx, `SET LOCAL search_path = "Paths", public`); err != nil {
		t.Fatal(err)
	}
	found, err := Subtree("Top.Blue").Where(p.Path.Gt("Top.Blue"), p.Aliases.Contains("Top.Berry")).Sole(ctx, tx)
	if err != nil || found.ID != saved.ID {
		t.Fatal(found, err)
	}
}

// A deployment can have a same-named type with the same OID and a changed
// extension membership. Refuse it before installing any codecs.
func testExtensionDrift(t *testing.T, conn *pgx.Conn) {
	ctx := t.Context()
	raw, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Rollback(ctx)
	tx := pg.Wrap(raw)
	if _, err = tx.Exec(ctx, `ALTER EXTENSION ltree DROP TYPE "Paths".ltree`); err != nil {
		t.Fatal(err)
	}
	if err = RegisterTypes(ctx, conn); err == nil || err.Error() != "record: expected extension-owned base type Paths.ltree" {
		t.Fatal("detached type", err)
	}
	for _, name := range []string{"NativeText.citext", "NativeText.hstore", "Paths.ltree"} {
		if _, ok := conn.TypeMap().TypeForName(name); ok {
			t.Fatal("partial registration", name)
		}
	}
}

// Rails bit_string_test.rb uses an eight-bit default and a varying
// four-bit value. PostgreSQL distinguishes zero bits from NULL.
func testBits(t *testing.T, conn *pgx.Conn) {
	ctx := t.Context()
	raw, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Rollback(ctx)
	tx := pg.Wrap(raw)
	p := Switches
	draft := p.New()
	row, err := p.Create(ctx, tx)
	if err != nil {
		t.Fatal(err)
	}
	draft.ID = row.ID
	if changed := p.Diff(&draft, &row); changed.Any() {
		t.Fatal("bit defaults", changed.Names())
	}
	if row.Flags.Len != 8 || row.Flags.Bytes[0] != 3 || row.Extra.Len != 4 || row.Extra.Bytes[0] != 0x30 || !row.EmptyBits.Valid || row.EmptyBits.Len != 0 || row.Missing != nil || row.Status.Len != 3 || row.Status.Bytes[0] != 0xa0 || row.Octet.Bytes[0] != 10 {
		t.Fatal(row)
	}
	row.Flags.Bytes[0] = 10
	row.Extra.Bytes[0] = 0x50
	row.Codes[0].Bytes[0] = 0x80
	row.Variants[0].Bytes[0] = 0x20
	if names := p.Diff(row.revision, &row).Names(); !slices.Equal(names, []string{"flags", "extra", "codes", "variants"}) {
		t.Fatal(names)
	}
	if _, err = p.Save(ctx, tx, row); err != nil {
		t.Fatal(err)
	}
	got, err := p.Where(p.Flags.Eq(*row.Octet)).Sole(ctx, tx)
	if err != nil || p.Diff(&row, got).Any() {
		t.Fatal(got, err)
	}
	if _, err = p.Save(ctx, tx, p.New()); err != nil {
		t.Fatal(err)
	}
	opts := record.BatchOptions[Switch]{Size: 1, Order: []arel.Order[*Switch]{p.Flags.Asc(), p.ID.Asc()}}
	var seen []byte
	err = p.FindEach(ctx, tx, opts, func(r *Switch) error {
		seen = append(seen, r.Flags.Bytes[0])
		r.Flags.Bytes[0] = 255
		return nil
	})
	if err != nil || !slices.Equal(seen, []byte{3, 10}) {
		t.Fatal("bit cursor", seen, err)
	}
}

// PostgreSQL keeps 24:00 distinct from midnight and rounds first at the
// explicit cast's precision, then at the column's precision.
func testClockDefaults(t *testing.T, conn *pgx.Conn) {
	ctx := t.Context()
	raw, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Rollback(ctx)
	tx := pg.Wrap(raw)
	p := Shifts
	draft := p.New()
	row, err := p.Create(ctx, tx)
	if err != nil {
		t.Fatal(err)
	}
	if draft.Computed != nil || row.Computed == nil {
		t.Fatal("LOCALTIME must be evaluated on insert")
	}
	draft.ID, draft.Computed = row.ID, row.Computed
	if changed := p.Diff(&draft, &row); changed.Any() {
		t.Fatal("clock defaults", changed.Names())
	}
	if row.Closes.Microseconds != (24*time.Hour).Microseconds() || row.Closes != *row.FinalHour || !row.Midnight.Valid || row.Midnight.Microseconds != 0 || row.Sample.Microseconds%1000000 != 460000 {
		t.Fatal(row)
	}
	row.Closes = row.Midnight
	row.FinalHour = nil
	row.Breaks[1] = row.Midnight
	if names := p.Diff(row.revision, &row).Names(); !slices.Equal(names, []string{"closes", "final_hour", "breaks"}) {
		t.Fatal(names)
	}
	saved, err := p.Save(ctx, tx, row)
	if err != nil || p.Diff(&row, &saved).Any() {
		t.Fatal(saved, err)
	}
	late, err := p.Save(ctx, tx, p.New())
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.Where(p.Closes.Gt(saved.Closes)).Sole(ctx, tx)
	if err != nil || got.ID != late.ID {
		t.Fatal(got, err)
	}
}

// Rails interval_test.rb uses a three-year default, millisecond precision
// and an array of terms. Check the native representation against INSERT.
func testIntervalDefaults(t *testing.T, conn *pgx.Conn) {
	ctx := t.Context()
	raw, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Rollback(ctx)
	tx := pg.Wrap(raw)
	p := Subscriptions
	draft := p.New()
	row, err := p.Create(ctx, tx)
	if err != nil {
		t.Fatal(err)
	}
	if draft.Computed != nil || row.Computed == nil || row.Computed.Days != 3 {
		t.Fatal("computed interval", draft.Computed, row.Computed)
	}
	draft.ID, draft.Computed = row.ID, row.Computed
	if changes := p.Diff(&draft, &row); changes.Any() {
		t.Fatal("interval defaults", changes.Names())
	}
	if row.DefaultTerm.Months != 36 || row.MinimumTerm.Months != 14 || row.MinimumTerm.Days != 3 || row.MinimumTerm.Microseconds != 14706235000 || row.Grace.Microseconds != 3600000000001000000 || row.Reminders[1].Microseconds != -1000 || row.Spans[0].Months != -12 || !row.Elapsed.Valid {
		t.Fatal(row)
	}
	// SQL compares all three terms equal. Date arithmetic distinguishes them.
	row.DefaultTerm = nil
	row.AllTerms[0] = pgtype.Interval{Days: 30, Valid: true}
	saved, err := p.Save(ctx, tx, row)
	if err != nil || saved.DefaultTerm != nil || saved.AllTerms[0] != row.AllTerms[0] {
		t.Fatal(saved, err)
	}
	saved.AllTerms[0] = pgtype.Interval{Microseconds: (720 * time.Hour).Microseconds(), Valid: true}
	again, err := p.Save(ctx, tx, saved)
	if err != nil || again.AllTerms[0] != saved.AllTerms[0] || p.New().AllTerms[0].Months != 1 {
		t.Fatal(again, err)
	}
}

// Active Record's interval average retains months, even though a Go
// time.Duration cannot represent a calendar month.
func testIntervalCalculations(t *testing.T, conn *pgx.Conn) {
	ctx := t.Context()
	raw, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Rollback(ctx)
	tx := pg.Wrap(raw)
	p := Subscriptions
	if _, err := p.Create(ctx, tx, p.DefaultTerm.Null()); err != nil {
		t.Fatal(err)
	}
	for _, months := range []int32{72, 4, 4} {
		if _, err := p.Create(ctx, tx, p.DefaultTerm.Set(pgtype.Interval{Months: months, Valid: true})); err != nil {
			t.Fatal(err)
		}
	}
	check := func(db record.DB, q record.Collection[Subscription], total, mean int32) {
		t.Helper()
		sum, err := record.Pick(ctx, db, arel.Sum(q, p.DefaultTerm))
		if err != nil || sum != (pgtype.Interval{Valid: true, Months: total}) {
			t.Fatal("sum", sum, err)
		}
		avg, err := record.Pick(ctx, db, arel.Average(q, p.DefaultTerm))
		if err != nil || (mean == 0) != (avg == nil) || avg != nil && *avg != (pgtype.Interval{Valid: true, Months: mean}) {
			t.Fatal("average", avg, err)
		}
	}
	check(tx, p.Distinct(), 76, 38)
	check(tx, p.Where(p.DefaultTerm.IsNull()), 0, 0)
	check(tx, p.None(), 0, 0)
	check(tx, p.Limit(0), 0, 0)
	check(tx, p.Offset(1), 0, 0)
	sum, err := record.Pick(ctx, tx, arel.Sum(p, p.DefaultTerm))
	if err != nil || sum != (pgtype.Interval{Months: 80, Valid: true}) {
		t.Fatal("sum with duplicates", sum, err)
	}
	avg, err := record.Pick(ctx, tx, arel.Average(p, p.DefaultTerm))
	if err != nil || avg == nil || *avg != (pgtype.Interval{Months: 26, Days: 20, Valid: true}) {
		t.Fatal("fractional month", avg, err)
	}
	empty := arel.Scalar[*Subscription](arel.Sum(p.Limit(0), p.DefaultTerm))
	zero, err := record.Pick(ctx, tx, empty.SelectFrom(p))
	if err != nil || zero != (pgtype.Interval{Valid: true}) {
		t.Fatal("nested empty sum", zero, err)
	}
}

// Generated search documents can dwarf the text they index. Keep the
// vector on the public row without retaining a second copy for Save.
func testComputedVectorRevision(t *testing.T, conn *pgx.Conn) {
	ctx := t.Context()
	p := Titles
	row, err := p.Create(ctx, pg.Wrap(conn), p.Tenant.Set(42), p.Title.Set("Campfire"), p.State.Set("draft"), p.Note.Set("vector"))
	if err != nil {
		t.Fatal(err)
	}
	before, err := p.Find(ctx, pg.Wrap(conn), row.ID)
	if err != nil {
		t.Fatal(err)
	}
	check := func(row Title, word string) {
		t.Helper()
		v := row.SearchDocument
		if v == nil || !v.Valid || len(v.Lexemes) != 1 || v.Lexemes[0].Word != word {
			t.Fatalf("expected %q in public search document, got %v", word, v)
		}
		if row.revision == nil || row.revision.Title != row.Title || row.revision.SearchDocument != nil {
			t.Fatal("revision must keep the title and omit the generated vector")
		}
	}
	check(before, "campfire")
	edit := before
	edit.Title = "Grail"
	after, err := p.Save(ctx, pg.Wrap(conn), edit)
	if err != nil {
		t.Fatal(err)
	}
	check(after, "grail")
	if p.Changes(after).Any() || !p.Diff(&before, &after).Changed(p.SearchDocument) {
		t.Fatal("only explicit Diff should include the recomputed vector")
	}
}

func TestWritableVectorRevision(t *testing.T) {
	m := Product{Search: &pgtype.TSVector{Valid: true, Lexemes: []pgtype.TSVectorLexeme{
		{Word: "one", Positions: []pgtype.TSVectorPosition{{Position: 1}}},
		{Word: "two", Positions: []pgtype.TSVectorPosition{{Position: 2}}},
		{Word: "three", Positions: []pgtype.TSVectorPosition{}},
		{Word: "four"},
	}}}
	snapshotProduct(&m)
	if Products.Diff(m.revision, &m).Any() {
		t.Fatal("snapshot changed nil or empty positions")
	}
	m.Search.Lexemes[0].Positions[0].Position = 7
	m.Search.Lexemes[1].Word = "edit"
	terms := m.revision.Search.Lexemes
	if terms[0].Positions[0].Position != 1 || terms[1].Word != "two" || cap(terms[0].Positions) != 1 {
		t.Fatal(terms)
	}
}

func testComputedKey(t *testing.T, conn *pgx.Conn) {
	ctx := t.Context()
	p := Slugs
	row, err := p.Create(ctx, pg.Wrap(conn), p.Code.Set("a1"))
	if err != nil {
		t.Fatal(err)
	}
	row.Digest[0] = 0
	row.Code = "b2"
	saved, err := p.Save(ctx, pg.Wrap(conn), row)
	if err != nil || !slices.Equal(saved.Digest, []byte{0xb2}) {
		t.Fatal(saved, err)
	}
	saved.Digest[0] = 0
	fresh, err := p.Save(ctx, pg.Wrap(conn), saved)
	if err != nil || !slices.Equal(fresh.Digest, []byte{0xb2}) {
		t.Fatal(fresh, err)
	}
}
