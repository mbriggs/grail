package record_test

import (
	"bytes"
	"encoding/json"
	"math"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"grail/arel"
	"grail/record"
)

func TestRailsDirtyNumbersAndArrays(t *testing.T) {
	const setup = `CREATE TEMPORARY TABLE readings (id bigint PRIMARY KEY, single real, value double precision, samples double precision[], taken_at timestamptz[], day date, price numeric(12,3), amounts numeric[]);
INSERT INTO readings VALUES(1,'NaN','NaN','{NaN,2}','{2020-01-02 03:00:00+00}', '2024-02-29',1.250,'{1.250}')`
	db, want := railsComparison(t, `
ActiveRecord::Base.connection.execute("`+setup+`")
class Reading < ActiveRecord::Base; end
r = Reading.find(1)
r.single = r.value = Float::NAN
r.samples = [Float::NAN, 2]
r.taken_at = [Time.new(2020, 1, 2, 4, 0, 0, "+01:00")]
r.day = Time.new(2024, 2, 29, 23, 30, 0, "-05:00")
r.price = BigDecimal("1.25")
r.amounts = [BigDecimal("1.2500")]
same = r.changed
r.price = BigDecimal("1.26")
r.amounts = [BigDecimal("1.2501")]
r.single = Float::INFINITY
r.value = 0.0
r.samples = [Float::NAN, 1]
r.taken_at = [Time.new(2020, 1, 2, 4, 0, 1, "+01:00")]
r.day = Time.utc(2024, 2, 29).getlocal("-05:00")
puts JSON.generate([same, r.changed])
`)
	ctx := t.Context()
	if _, err := db.Exec(ctx, setup); err != nil {
		t.Fatal(err)
	}
	type reading struct {
		ID      int64
		Single  float32
		Value   float64
		Samples []float64
		TakenAt []time.Time `db:"taken_at"`
		Day     time.Time
		Price   pgtype.Numeric
		Amounts []pgtype.Numeric
	}
	old, err := record.From[reading]("", "readings").Sole(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	names := func(r reading) []string {
		var d record.Diff[reading]
		record.Compare(&d, arel.Column[reading, float32]("single"), old.Single, r.Single)
		record.Compare(&d, arel.Column[reading, float64]("value"), old.Value, r.Value)
		record.Compare(&d, arel.Column[reading, []float64]("samples"), old.Samples, r.Samples)
		record.Compare(&d, arel.Column[reading, []time.Time]("taken_at"), old.TakenAt, r.TakenAt)
		record.Compare(&d, record.DateField(arel.Column[reading, time.Time]("day")), old.Day, r.Day)
		record.Compare(&d, arel.Column[reading, pgtype.Numeric]("price"), old.Price, r.Price)
		record.Compare(&d, arel.Column[reading, []pgtype.Numeric]("amounts"), old.Amounts, r.Amounts)
		return d.Names()
	}
	r := reading{ID: 1, Single: float32(math.NaN()), Value: math.NaN(), Samples: []float64{math.NaN(), 2},
		TakenAt: []time.Time{time.Date(2020, 1, 2, 4, 0, 0, 0, time.FixedZone("east", 3600))}}
	west := time.FixedZone("west", -5*3600)
	r.Day = time.Date(2024, 2, 29, 23, 30, 0, 0, west)
	r.Price = pgtype.Numeric{Int: big.NewInt(125), Exp: -2, Valid: true}
	r.Amounts = []pgtype.Numeric{{Int: big.NewInt(12500), Exp: -4, Valid: true}}
	same := names(r)
	r.Price.Int.SetInt64(126)
	r.Amounts[0].Int.SetInt64(12501)
	r.Day = old.Day.In(west)
	r.Single, r.Value, r.Samples[1] = float32(math.Inf(1)), 0, 1
	r.TakenAt[0] = r.TakenAt[0].Add(time.Second)
	got, err := json.Marshal([][]string{same, names(r)})
	if err != nil || !bytes.Equal(got, bytes.TrimSpace(want)) {
		t.Fatalf("Rails %sGrail %s (%v)", want, got, err)
	}
}

func TestRailsDirty(t *testing.T) {
	root := os.Getenv("GRAIL_RAILS_ROOT")
	if root == "" {
		t.Skip("set GRAIL_RAILS_ROOT to a Rails checkout")
	}
	cmd := exec.CommandContext(t.Context(), "ruby", "-I"+filepath.Join(root, "activesupport/lib"), "-I"+filepath.Join(root, "activemodel/lib"), "-ractive_model", "-rjson", "-e", `
class Item
  include ActiveModel::Dirty
  define_attribute_methods :stock, :name
  attr_reader :stock, :name
  def initialize
    @stock = 0
    @name = "tea"
  end
  def stock=(x)
    stock_will_change! unless @stock == x
    @stock = x
  end
  def name=(x)
    name_will_change! unless @name == x
    @name = x
  end
end
item = Item.new
item.name = nil
item.stock = 1
item.stock = 3
puts JSON.generate(item.changes)
item.restore_attributes([:name])
puts JSON.generate(item.changes)
item.changes_applied
puts JSON.generate(item.previous_changes)
puts JSON.generate(item.changes)
`)
	want, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(want))
	}
	name := arel.Column[item, string]("name")
	stock := arel.Column[item, int]("stock")
	var got bytes.Buffer
	write := func(d record.Diff[item]) {
		t.Helper()
		row := map[string][2]any{}
		if delta := record.NullableChangeFor(d, name); delta.Changed() {
			row["name"] = [2]any{delta.Before, delta.After}
		}
		if delta := record.ChangeFor(d, stock); delta.Changed() {
			row["stock"] = [2]any{delta.Before, delta.After}
		}
		if err := json.NewEncoder(&got).Encode(row); err != nil {
			t.Fatal(err)
		}
	}
	type row struct {
		name  *string
		stock int
	}
	tea := "tea"
	original := row{name: &tea}
	current := original
	diff := func() record.Diff[item] {
		var d record.Diff[item]
		record.CompareNullable(&d, name, original.name, current.name)
		record.Compare(&d, stock, original.stock, current.stock)
		return d
	}
	current.name = nil
	current.stock = 1
	current.stock = 3
	write(diff())
	current.name = original.name
	write(diff())
	previous := diff()
	original = current
	write(previous)
	write(diff())
	if !bytes.Equal(got.Bytes(), want) {
		t.Fatalf("Rails %sGrail %s", want, got.String())
	}
}
