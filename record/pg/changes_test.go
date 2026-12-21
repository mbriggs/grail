package pg_test

import (
	"math"
	"math/big"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
)

type item struct{}

// Each class is one value. SQLite's dynamic columns can put any two
// representations in the same comparison, including unrelated types.
func TestDiffValueClasses(t *testing.T) {
	now := time.Now()
	there := now.In(time.FixedZone("east", 5*3600))
	nan, other := math.NaN(), math.Float64frombits(0xfff8000000000002)
	classes := [][]any{
		{nil}, {false}, {0}, {""},
		{now, there}, {there.Add(time.Nanosecond)},
		{float32(nan), float32(other)}, {nan, other},
		{0.0, math.Copysign(0, -1)}, {math.Inf(1)}, {math.Inf(-1)},
		{[]byte(nil)}, {[]byte{}}, {[]byte{1}},
		{[]float32(nil)}, {[]float32{}}, {[]float32{float32(nan)}, []float32{float32(other)}},
		{[]float64(nil)}, {[]float64{}}, {[]float64{nan, 1}, []float64{other, 1}},
		{[]float64{1, nan}}, {[]float64{nan}}, {[]float64{nan, 2}},
		{[]time.Time(nil)}, {[]time.Time{}}, {[]time.Time{now}, []time.Time{there}},
		{[]time.Time{there.Add(time.Nanosecond)}},
	}
	classes = append(classes, geometryClasses(nan, other)...)
	classes = append(classes, decimalClasses()...)
	field := arel.Column[*item, any]("mixed")
	for i, left := range classes {
		for j, right := range classes {
			for _, a := range left {
				for _, b := range right {
					var d record.Diff[item]
					record.Compare(&d, field, a, b, pgdb.Equal)
					var fields record.Row[item]
					record.AppendChange(&fields, field, a, b, false, pgdb.Equal)
					if (len(fields) > 0) != (i != j) {
						t.Fatalf("save mismatch for classes %d/%d", i, j)
					}
					if d.Any() != (i != j) {
						t.Fatalf("classes %d and %d, %#v and %#v, changed %v", i, j, a, b, d.Any())
					}
				}
			}
		}
	}
}

func geometryClasses(nan, other float64) [][]any {
	a, b := pgtype.Vec2{X: nan}, pgtype.Vec2{X: other}
	pa, pb := [2]pgtype.Vec2{a, {}}, [2]pgtype.Vec2{b, {}}
	return [][]any{
		{pgtype.Point{P: a, Valid: true}, pgtype.Point{P: b, Valid: true}},
		{pgtype.Box{P: pa, Valid: true}, pgtype.Box{P: pb, Valid: true}},
		{pgtype.Lseg{P: pa, Valid: true}, pgtype.Lseg{P: pb, Valid: true}},
		{pgtype.Circle{R: nan, Valid: true}, pgtype.Circle{R: other, Valid: true}}, {pgtype.Circle{P: a, Valid: true}},
		{pgtype.Line{A: nan, Valid: true}, pgtype.Line{A: other, Valid: true}}, {pgtype.Line{B: nan, Valid: true}},
		{pgtype.Path{P: pa[:], Valid: true}, pgtype.Path{P: pb[:], Valid: true}}, {pgtype.Path{P: pa[:], Closed: true, Valid: true}},
		{pgtype.Polygon{P: pa[:], Valid: true}, pgtype.Polygon{P: pb[:], Valid: true}},
		{pgtype.Point{}, pgtype.Point{P: a}},
		{pgtype.Box{}, pgtype.Box{P: pa}},
		{pgtype.Lseg{}, pgtype.Lseg{P: pa}},
		{pgtype.Circle{}, pgtype.Circle{P: a, R: nan}},
		{pgtype.Line{}, pgtype.Line{B: nan}},
		{pgtype.Path{}, pgtype.Path{P: pa[:], Closed: true}},
		{pgtype.Polygon{}, pgtype.Polygon{P: pa[:]}},
		{[]pgtype.Point(nil)}, {[]pgtype.Point{}},
		{[]pgtype.Point{{}}, []pgtype.Point{{P: b}}},
		{[]pgtype.Point{{P: a, Valid: true}}, []pgtype.Point{{P: b, Valid: true}}},
	}
}

func TestDiffColumnValues(t *testing.T) {
	var diff record.Diff[item]
	now := time.Now()
	utc := now.UTC()
	record.CompareNullable(&diff, arel.Column[*item, time.Time]("at"), &now, &utc, pgdb.Equal)
	data := arel.Column[*item, []byte]("data")
	record.Compare(&diff, data, []byte("a"), []byte("a"), pgdb.Equal)
	record.Compare(&diff, arel.Column[*item, []byte]("empty"), nil, []byte{}, pgdb.Equal)
	value := arel.Column[*item, any]("value")
	record.Compare(&diff, value, any([]byte("a")), any([]byte("a")), pgdb.Equal)
	if diff.Changed(value) || diff.Names() == nil {
		t.Fatal("dynamic blobs differ")
	}
	record.Compare(&diff, value, any([]byte("a")), any("a"), pgdb.Equal)
	record.Compare(&diff, arel.Column[*item, []int]("ids"), []int{1}, []int{1, 2}, pgdb.Equal)
	if !slices.Equal(diff.Names(), []string{"empty", "value", "ids"}) || diff.Changed(data) {
		t.Fatal(diff.Names())
	}
	diff.Names()[1] = "changed"
	if !diff.Changed(value) {
		t.Fatal("Names exposed mutable column list")
	}
}

func TestCompareNullable(t *testing.T) {
	col := arel.Column[*item, int]("count")
	for _, tc := range []struct {
		before, after *int
		changed       bool
	}{{nil, nil, false}, {nil, new(int), true}, {new(int), nil, true}, {new(int), new(int), false}} {
		var d record.Diff[item]
		record.CompareNullable(&d, col, tc.before, tc.after, pgdb.Equal)
		var fields record.Row[item]
		record.AppendNullableChange(&fields, col, tc.before, tc.after, pgdb.Equal)
		if (len(fields) > 0) != tc.changed || tc.changed && (fields[0].Value() == nil) != (tc.after == nil) {
			t.Fatal(tc, fields)
		}
		if d.Changed(col) != tc.changed || d.Any() != tc.changed {
			t.Fatal(tc, d.Names())
		}
	}
}

func TestCalendarDateChanges(t *testing.T) {
	day := record.DateField(arel.Column[*item, time.Time]("day"))
	days := record.DateField(arel.Column[*item, []time.Time]("days"))
	for _, base := range []time.Time{
		time.Date(2024, 2, 29, 0, 0, 0, 0, time.UTC),
		time.Date(2025, 12, 31, 23, 59, 59, 0, time.UTC),
	} {
		for offset := -12 * 60; offset <= 14*60; offset += 15 {
			zone := time.FixedZone("", offset*60)
			for _, at := range []time.Time{base.In(zone), base.Add(12 * time.Hour).In(zone)} {
				want := at.Format(time.DateOnly) != base.Format(time.DateOnly)
				var delta record.Diff[item]
				record.Compare(&delta, day, base, at, pgdb.Equal)
				record.Compare(&delta, days, []time.Time{base, base}, []time.Time{base, at}, pgdb.Equal)
				var fields record.Row[item]
				record.AppendChange(&fields, day, base, at, false, pgdb.Equal)
				if delta.Changed(day) != want || delta.Changed(days) != want || (len(fields) > 0) != want {
					t.Fatalf("%v to %v: %v, %d assignments, want changed=%v", base, at, delta.Names(), len(fields), want)
				}
			}
		}
	}
}

func TestWallTimeChanges(t *testing.T) {
	const layout = time.DateTime + ".000000000"
	field := record.WallTimeField(arel.Column[*item, time.Time]("starts_at"))
	base := time.Date(2024, 2, 29, 23, 59, 59, 0, time.UTC)
	for offset := -12 * 60; offset <= 14*60; offset += 15 {
		zone := time.FixedZone("", offset*60)
		sameClock := base.Add(-time.Duration(offset) * time.Minute).In(zone)
		for _, at := range []time.Time{base.In(zone), sameClock, sameClock.Add(time.Nanosecond), sameClock.Add(time.Second)} {
			want := base.Format(layout) != at.Format(layout)
			var delta record.Diff[item]
			record.Compare(&delta, field, base, at, pgdb.Equal)
			var fields record.Row[item]
			record.AppendChange(&fields, field, base, at, false, pgdb.Equal)
			if delta.Changed(field) != want || (len(fields) > 0) != want {
				t.Fatalf("%v to %v: %v, %d assignments, want changed=%v", base, at, delta.Names(), len(fields), want)
			}
		}
	}
}

func decimalClasses() [][]any {
	number := func(n int64, exp int32) pgtype.Numeric {
		return pgtype.Numeric{Int: big.NewInt(n), Exp: exp, Valid: true}
	}
	a, b := number(125, -2), number(1250, -3)
	return [][]any{
		{pgtype.Numeric{}}, {number(0, -3), pgtype.Numeric{Valid: true}},
		{a, b, number(125, -2)}, {number(-125, -2)}, {number(125, 2), number(12500, 0)},
		{number(9007199254740992, 0)}, {number(9007199254740993, 0)},
		{pgtype.Numeric{NaN: true, Valid: true}}, {pgtype.Numeric{InfinityModifier: pgtype.Infinity, Valid: true}}, {pgtype.Numeric{InfinityModifier: pgtype.NegativeInfinity, Valid: true}},
		{[]pgtype.Numeric(nil)}, {[]pgtype.Numeric{}}, {[]pgtype.Numeric{a}, []pgtype.Numeric{b}}, {[]pgtype.Numeric{a, {}}}, {[]pgtype.Numeric{{}, b}},
	}
}
