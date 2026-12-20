package record_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	_ "modernc.org/sqlite"
)

// Each observation has a unique bit. The sum identifies every row in
// the frame, including readings where the stock change is unknown.
const stockSetup = `CREATE TEMP TABLE readings(id integer PRIMARY KEY,sku integer,day integer,units integer,bit_value integer, observed_at timestamp);
 INSERT INTO readings VALUES
 (1,1,1,5,1,'2025-01-01 09:00:00'),(2,1,1,-1,2,'2025-01-01 09:00:00'),
 (3,1,2,NULL,4,'2025-01-02 09:00:00'),(4,1,4,7,8,'2025-01-04 09:00:00'),
 (5,1,8,2,16,'2025-01-08 09:00:00'),(6,1,8,-3,32,'2025-01-08 08:00:00'),
 (7,2,2,NULL,64,'2025-01-02 09:00:00'),(8,2,5,9,128,'2025-01-05 09:00:00')`

type reading struct{}

var (
	observations = arel.From[reading]("", "readings")
	readingID    = arel.Column[reading, int32]("id")
	sku          = arel.Column[reading, int32]("sku")
	day          = arel.Column[reading, int32]("day")
	units        = arel.NumericColumn[reading, int32, int64, float64]("units")
	bits         = arel.NumericColumn[reading, int32, int64, float64]("bit_value")
)

type neighbors struct {
	Previous, Next, Current, Earlier *int32
}

type movement struct {
	neighbors
	LastThree, LastThreeDays *int64
	Known, ThroughDay, Total int64
}

func inventoryReport() arel.RowProjection[movement] {
	daily := arel.PartitionBy[reading](sku).Order(day.Asc())
	each := daily.Order(readingID.Asc())
	rows := each.RowsBetween(arel.Preceding(2), arel.CurrentRow())
	days := daily.RangeBetween(arel.Preceding(2), arel.CurrentRow())
	at := arel.Column[reading, time.Time]("observed_at")
	sequence := arel.PartitionBy[reading](sku).Order(at.Asc(), readingID.Asc())
	return arel.SelectInto(observations.Order(readingID.Asc()),
		arel.IntoNull(arel.Lag(units, 2, -99).Over(sequence), func(r *movement) **int32 { return &r.Previous }),
		arel.IntoNull(arel.Lead(units, 2, 99).Over(sequence), func(r *movement) **int32 { return &r.Next }),
		arel.IntoNull(arel.Lead(units, 0, 99).Over(sequence), func(r *movement) **int32 { return &r.Current }),
		arel.IntoNull(arel.Lag(units, 2).Over(sequence), func(r *movement) **int32 { return &r.Earlier }),
		arel.IntoNull(units.Sum().Over(rows), func(r *movement) **int64 { return &r.LastThree }),
		arel.IntoNull(units.Sum().Over(days), func(r *movement) **int64 { return &r.LastThreeDays }),
		arel.Into(units.Count().Over(rows), func(r *movement) *int64 { return &r.Known }),
		arel.Into(arel.Count[reading]().Over(daily), func(r *movement) *int64 { return &r.ThroughDay }),
		arel.Into(arel.Count[reading]().Over(rows.Entire()), func(r *movement) *int64 { return &r.Total }))
}

func TestRailsInventoryWindows(t *testing.T) {
	db, out := railsComparison(t, `
ActiveRecord::Base.connection.execute("`+stockSetup+`")
class Reading < ActiveRecord::Base; end
r = Reading.arel_table
by_day = Arel::Nodes::Window.new.partition(r[:sku]).order(r[:day])
rows = by_day.dup.order(r[:id])
days = by_day.dup
[rows, days].zip([:rows, :range]).each do |window, mode|
  ends = Arel::Nodes::And.new([Arel::Nodes::Preceding.new(2), Arel::Nodes::CurrentRow.new])
  window.frame(Arel::Nodes::Between.new(window.public_send(mode), ends))
end
all = Arel::Nodes::Window.new.partition(r[:sku])
sequence = Arel::Nodes::Window.new.partition(r[:sku]).order(r[:observed_at], r[:id])
neighbors = [["lag", 2, -99], ["lead", 2, 99], ["lead", 0, 99], ["lag", 2]].map do |name, *args|
  Arel::Nodes::NamedFunction.new(name, [r[:units], *args]).over(sequence)
end
result = Reading.order(:id).pluck(*neighbors, r[:units].sum.over(rows), r[:units].sum.over(days),
 r[:units].count.over(rows), r[:id].count.over(by_day), r[:id].count.over(all))
puts JSON.generate(result.map { |row| %w[Previous Next Current Earlier LastThree LastThreeDays Known ThroughDay Total].zip(row).to_h })
`)
	var want []movement
	if err := json.Unmarshal(out, &want); err != nil || len(want) != 8 {
		t.Fatal(string(out), err)
	}
	ctx := t.Context()
	if _, err := db.Exec(ctx, stockSetup); err != nil {
		t.Fatal(err)
	}
	got, err := record.Pluck(ctx, db, inventoryReport())
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal(got, err, string(out))
	}
}

func TestInventoryWindows(t *testing.T) {
	t.Run("postgres", func(t *testing.T) {
		ctx := t.Context()
		db, err := testdb.Postgres(t).Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Release()
		if _, execErr := db.Exec(ctx, stockSetup); execErr != nil {
			t.Fatal(execErr)
		}
		got, err := record.Pluck(ctx, db, inventoryReport())
		checkInventory(t, got, err)
		checkFrames(t, func(p arel.Projection[int64]) ([]int64, error) { return record.Pluck(ctx, db, p) })
	})
	t.Run("sqlite", func(t *testing.T) {
		ctx := t.Context()
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer testcases.Close(t, db)
		db.SetMaxOpenConns(1)
		if _, execErr := db.ExecContext(ctx, stockSetup); execErr != nil {
			t.Fatal(execErr)
		}
		got, err := sqlite.Pluck(ctx, db, inventoryReport())
		checkInventory(t, got, err)
		checkFrames(t, func(p arel.Projection[int64]) ([]int64, error) { return sqlite.Pluck(ctx, db, p) })
	})
}

func checkInventory(t *testing.T, got []movement, err error) {
	t.Helper()
	value := func(v int64) *int64 { return &v }
	// Chronological order differs from ID order for readings 5 and 6.
	n := func(v int32) *int32 { return &v }
	want := []movement{
		{neighbors{n(-99), nil, n(5), nil}, value(5), value(4), 1, 2, 6},
		{neighbors{n(-99), n(7), n(-1), nil}, value(4), value(4), 2, 2, 6},
		{neighbors{n(5), n(-3), nil, n(5)}, value(4), value(4), 2, 3, 6},
		{neighbors{n(-1), n(2), n(7), n(-1)}, value(6), value(7), 2, 4, 6},
		{neighbors{n(7), n(99), n(2), n(7)}, value(9), value(-1), 2, 6, 6},
		{neighbors{nil, n(99), n(-3), nil}, value(6), value(-1), 3, 6, 6},
		{neighbors{n(-99), n(99), nil, nil}, nil, nil, 0, 1, 2},
		{neighbors{n(-99), n(99), n(9), nil}, value(9), value(9), 1, 2, 2},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		data, _ := json.Marshal(got)
		t.Fatal(string(data), err)
	}
}

// Positions are row numbers, day numbers or dense ranks within each SKU.
// The first six readings belong to one SKU and the final two to another.
func expectedMask(positions []int, row, dir, start, end int) int64 {
	var mask int64
	for j, pos := range positions {
		delta := (pos - positions[row]) * dir
		if (row < 6) == (j < 6) && start <= delta && delta <= end {
			mask |= 1 << j
		}
	}
	return mask
}

func checkFrames(t *testing.T, pluck func(arel.Projection[int64]) ([]int64, error)) {
	run := testcases.Expect(t, 168)
	// SQL restricts the ordering of endpoint categories. Within a category
	// both orders are legal, even when the result is an empty frame.
	bounds := []struct {
		bound              arel.FrameBound
		category, distance int
	}{
		{arel.UnboundedPreceding(), -2, math.MinInt},
		{arel.Preceding(2), -1, -2},
		{arel.Preceding(1), -1, -1},
		{arel.CurrentRow(), 0, 0},
		{arel.Following(1), 1, 1},
		{arel.Following(2), 1, 2},
		{arel.UnboundedFollowing(), 2, math.MaxInt},
	}
	for _, dir := range []int{1, -1} {
		d, i := day.Asc(), readingID.Asc()
		if dir < 0 {
			d, i = day.Desc(), readingID.Desc()
		}
		base := arel.PartitionBy[reading](sku).Order(d)
		for _, mode := range []struct {
			name      string
			between   func(arel.FrameBound, arel.FrameBound) arel.Window[reading]
			positions []int
		}{
			{"rows", base.Order(i).RowsBetween, []int{1, 2, 3, 4, 5, 6, 1, 2}},
			{"range", base.RangeBetween, []int{1, 1, 2, 4, 8, 8, 2, 5}},
			{"groups", base.GroupsBetween, []int{1, 1, 2, 3, 4, 4, 1, 2}},
		} {
			for a, start := range bounds {
				for b, end := range bounds {
					if start.category == 2 || end.category == -2 || start.category > end.category {
						continue
					}
					run(fmt.Sprintf("%s/%d/%d_%d", mode.name, dir, a, b), func(t *testing.T) {
						window := mode.between(start.bound, end.bound)
						mask := bits.Sum().Over(window).Coalesce(arel.Bind[reading](int64(0)))
						got, err := pluck(mask.SelectFrom(observations.Order(readingID.Asc())))
						if err != nil || len(got) != len(mode.positions) {
							t.Fatal(got, err)
						}
						for i := range mode.positions {
							want := expectedMask(mode.positions, i, dir, start.distance, end.distance)
							if got[i] != want {
								t.Fatalf("reading %d rows %08b, want %08b", i+1, got[i], want)
							}
						}
					})
				}
			}
		}
	}
}

// Compare the DELETE output and surviving IDs separately, including
// a replay that must return no rows.
func TestRailsRetireReadings(t *testing.T) {
	db, out := railsComparison(t, `
db = ActiveRecord::Base.connection
db.execute("`+stockSetup+`")
class Reading < ActiveRecord::Base; end
history = []
[2, 2, 4].each do |through|
  removed = Arel.sql("DELETE FROM readings WHERE day <= ? RETURNING id", through)
  ids = Reading.with(removed: removed).from("removed").order("removed.id").pluck("removed.id")
  history << [ids, Reading.order(:id).ids]
end
puts JSON.generate(history)
`)
	var want [][2][]int32
	if err := json.Unmarshal(out, &want); err != nil || len(want) != 3 {
		t.Fatal(err, string(out))
	}
	ctx := t.Context()
	if _, err := db.Exec(ctx, stockSetup); err != nil {
		t.Fatal(err)
	}
	for i, through := range []int32{2, 2, 4} {
		retire := arel.Delete[reading]("", "readings").Where(day.Expr().Lte(through)).Returning(readingID)
		removed := arel.From[reading]("", "removed").With(arel.Write("removed", retire))
		for j, src := range []arel.Select[reading]{removed, observations} {
			got, err := record.Pluck(ctx, db, readingID.SelectFrom(src.Order(readingID.Asc())))
			if err != nil || !slices.Equal(got, want[i][j]) {
				t.Fatal(through, j, got, want[i][j], err)
			}
		}
	}
}
