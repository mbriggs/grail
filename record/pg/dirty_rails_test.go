package pg_test

import (
	"bytes"
	"encoding/json"
	"math"
	"math/big"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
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
		Day     time.Time
		Price   pgtype.Numeric
		Samples []float64
		TakenAt []time.Time `db:"taken_at"`
		Amounts []pgtype.Numeric
		ID      int64
		Value   float64
		Single  float32
	}
	old, err := pgRelation[reading]("", "readings").Sole(ctx, pgdb.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	names := func(r reading) []string {
		var d record.Diff[reading]
		record.Compare(&d, arel.Column[*reading, float32]("single"), old.Single, r.Single, pgdb.Equal)
		record.Compare(&d, arel.Column[*reading, float64]("value"), old.Value, r.Value, pgdb.Equal)
		record.Compare(&d, arel.Column[*reading, []float64]("samples"), old.Samples, r.Samples, pgdb.Equal)
		record.Compare(&d, arel.Column[*reading, []time.Time]("taken_at"), old.TakenAt, r.TakenAt, pgdb.Equal)
		record.Compare(&d, record.DateField(arel.Column[*reading, time.Time]("day")), old.Day, r.Day, pgdb.Equal)
		record.Compare(&d, arel.Column[*reading, pgtype.Numeric]("price"), old.Price, r.Price, pgdb.Equal)
		record.Compare(&d, arel.Column[*reading, []pgtype.Numeric]("amounts"), old.Amounts, r.Amounts, pgdb.Equal)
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
	want, err := os.ReadFile("testdata/rails/TestRailsDirty.out")
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("GRAIL_RAILS_ROOT") != "" {
		root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
		cmd := testcases.Ruby(t.Context(), "-I"+filepath.Join(root, "activesupport/lib"), "-I"+filepath.Join(root, "activemodel/lib"), "-ractive_model", "-rjson", "-e", `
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
		live, rubyErr := cmd.CombinedOutput()
		if rubyErr != nil || !bytes.Equal(want, live) {
			t.Fatal(rubyErr, string(live))
		}
	}
	name := arel.Column[*item, string]("name")
	stock := arel.Column[*item, int]("stock")
	var got bytes.Buffer
	type row struct {
		name  *string
		stock int
	}
	tea := "tea"
	original := row{name: &tea}
	current := original
	write := func(d record.Diff[item], before, after row) {
		t.Helper()
		row := map[string][2]any{}
		if d.Changed(name) {
			row["name"] = [2]any{before.name, after.name}
		}
		if d.Changed(stock) {
			row["stock"] = [2]any{before.stock, after.stock}
		}
		if err := json.NewEncoder(&got).Encode(row); err != nil {
			t.Fatal(err)
		}
	}
	diff := func() record.Diff[item] {
		var d record.Diff[item]
		record.CompareNullable(&d, name, original.name, current.name, pgdb.Equal)
		record.Compare(&d, stock, original.stock, current.stock, pgdb.Equal)
		return d
	}
	current.name = nil
	current.stock = 1
	current.stock = 3
	write(diff(), original, current)
	current.name = original.name
	write(diff(), original, current)
	previous, before := diff(), original
	original = current
	write(previous, before, current)
	write(diff(), original, current)
	if !bytes.Equal(got.Bytes(), want) {
		t.Fatalf("Rails %sGrail %s", want, got.String())
	}
}

// Read real Active Record writes through pgx, including NULL map entries,
// SQL NULL, and literal "NULL". Compare dirty fields before and after reload.
func TestRailsHstoreChanges(t *testing.T) {
	db, want := railsComparison(t, `
db = ActiveRecord::Base.connection
db.enable_extension("hstore")
db.create_table(:profiles) do |t|
  t.hstore :settings, default: ""
  t.hstore :tags
  t.hstore :payload, array: true
end
class Profile < ActiveRecord::Base; end
Profile.create!(payload: [{"status" => "NULL"}])
p = Profile.create!(payload: [{"status" => "NULL"}]).reload
before = p.changed
p.settings["language"] = "fr"
p.tags = {"a,b" => nil, "line" => "one\ntwo"}
p.payload.first["status"] = nil
changed = p.changed
p.save!
puts JSON.generate([before, changed, p.reload.changed])
`)
	ctx := t.Context()
	if os.Getenv("GRAIL_RAILS_ROOT") == "" {
		// The live comparison creates these two rows through Active Record.
		if _, setupErr := db.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS hstore;
            CREATE TABLE profiles(id bigint PRIMARY KEY, settings hstore NOT NULL DEFAULT '',tags hstore,payload hstore[]);
            INSERT INTO profiles(id,payload) VALUES (1,ARRAY[hstore('status','NULL')]);
            INSERT INTO profiles VALUES (2,hstore('language','fr'), hstore(ARRAY['a,b','line'], ARRAY[NULL,E'one\ntwo']),ARRAY[hstore('status',NULL::text)]);`); setupErr != nil {
			t.Fatal(setupErr)
		}
	}
	var oid uint32
	if err := db.QueryRow(ctx, "SELECT 'hstore'::regtype::oid").Scan(&oid); err != nil {
		t.Fatal(err)
	}
	db.TypeMap().RegisterType(&pgtype.Type{Name: "hstore", OID: oid, Codec: pgtype.HstoreCodec{}})
	array, err := db.LoadType(ctx, "_hstore")
	if err != nil {
		t.Fatal(err)
	}
	db.TypeMap().RegisterType(array)
	type profile struct {
		Settings pgtype.Hstore
		Tags     *pgtype.Hstore
		Payload  []pgtype.Hstore
		ID       int64
	}
	id := arel.Column[*profile, int64]("id")
	rows, err := pgRelation[profile]("public", "profiles").Order(id.Asc()).All(ctx, pgdb.Wrap(db))
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	diff := func(a, b profile) []string {
		var d record.Diff[profile]
		record.Compare(&d, arel.Column[*profile, pgtype.Hstore]("settings"), a.Settings, b.Settings, pgdb.Equal)
		record.CompareNullable(&d, arel.Column[*profile, pgtype.Hstore]("tags"), a.Tags, b.Tags, pgdb.Equal)
		record.Compare(&d, arel.Column[*profile, []pgtype.Hstore]("payload"), a.Payload, b.Payload, pgdb.Equal)
		return append([]string{}, d.Names()...)
	}
	fr, line, status := "fr", "one\ntwo", "NULL"
	a := profile{Settings: pgtype.Hstore{}, Payload: []pgtype.Hstore{{"status": &status}}}
	b := profile{Settings: pgtype.Hstore{"language": &fr}, Tags: &pgtype.Hstore{"a,b": nil, "line": &line}, Payload: []pgtype.Hstore{{"status": nil}}}
	got, err := json.Marshal([][]string{diff(a, rows[0]), diff(rows[0], rows[1]), diff(b, rows[1])})
	if err != nil || !bytes.Equal(got, bytes.TrimSpace(want)) {
		t.Fatalf("Grail %s, Rails %s, %v", got, want, err)
	}
}

// Compare every possible change of prefix width on an otherwise identical
// network. Ruby IPAddr equality alone ignores the mask.
func TestRailsNetworkChanges(t *testing.T) {
	_, want := railsComparison(t, `
ActiveRecord::Base.connection.create_table(:workstations) do |t|
  t.cidr :network
  t.macaddr :hardware
end
class Workstation < ActiveRecord::Base; end
w = Workstation.new(hardware: "ab:cd:ef:01:02:03")
w.clear_changes_information
w.hardware = w.hardware.swapcase
out = [w.hardware_changed?]
[["0.0.0.0", 32], ["::", 128]].each do |addr, bits|
  (0..bits).each do |old|
    w.network = "#{addr}/#{old}"
    w.clear_changes_information
    (0..bits).each do |width|
      w.network = "#{addr}/#{width}"
      out << w.network_changed?
    end
  end
end
puts JSON.generate(out)
`)
	type workstation struct{}
	network := arel.Column[*workstation, netip.Prefix]("network")
	hardware := arel.Column[*workstation, net.HardwareAddr]("hardware")
	lower, err := net.ParseMAC("ab:cd:ef:01:02:03")
	if err != nil {
		t.Fatal(err)
	}
	upper, err := net.ParseMAC("AB:CD:EF:01:02:03")
	if err != nil {
		t.Fatal(err)
	}
	var rails []bool
	if err := json.Unmarshal(want, &rails); err != nil || len(rails) != 1+33*33+129*129 {
		t.Fatal(err, len(rails))
	}
	var mac record.Diff[workstation]
	record.Compare(&mac, hardware, lower, upper, pgdb.Equal)
	if mac.Any() || rails[0] {
		t.Fatal("MAC address case marked dirty")
	}
	i := 1
	for _, addr := range []netip.Addr{netip.IPv4Unspecified(), netip.IPv6Unspecified()} {
		for old := 0; old <= addr.BitLen(); old++ {
			for width := 0; width <= addr.BitLen(); width++ {
				var change record.Diff[workstation]
				record.Compare(&change, network, netip.PrefixFrom(addr, old), netip.PrefixFrom(addr, width), pgdb.Equal)
				if change.Any() != (old != width) || change.Any() != rails[i] {
					t.Fatalf("%s /%d to /%d: Rails changed=%v, Grail changed=%v", addr, old, width, rails[i], change.Any())
				}
				i++
			}
		}
	}
}

// Include identical packed bytes with different lengths, empty bits and SQL NULL.
func TestRailsBitChanges(t *testing.T) {
	db, want := railsComparison(t, `
ActiveRecord::Base.connection.create_table(:switches) do |t|
  t.bit :flags, limit: 8, default: "00000011"
  t.bit_varying :extra, limit: 5, default: "0011"
end
class Switch < ActiveRecord::Base; end
s = Switch.new
raise unless [s.flags, s.extra] == ["00000011", "0011"]
values = [nil] + (1..63).map { |n| n.to_s(2)[1..] }
puts JSON.generate(values.flat_map do |before|
  s.extra = before
  s.clear_changes_information
  values.map do |after|
    s.extra = after
    s.extra_changed?
  end
end)
`)
	var rails []bool
	if err := json.Unmarshal(want, &rails); err != nil || len(rails) != 64*64 {
		t.Fatal(len(rails), err)
	}
	type switches struct{}
	field := arel.Column[*switches, pgtype.Bits]("extra")
	var values [64]*pgtype.Bits
	for i := 1; i < len(values); i++ {
		bits := strconv.FormatInt(int64(i), 2)[1:]
		var v pgtype.Bits
		if err := v.Scan(bits); err != nil {
			t.Fatal(err)
		}
		values[i] = &v
	}
	for i, before := range values {
		for j, after := range values {
			var d record.Diff[switches]
			record.CompareNullable(&d, field, before, after, pgdb.Equal)
			if d.Any() != (i != j) || rails[i*64+j] != d.Any() {
				t.Fatalf("%d to %d: Grail %t Rails %t", i, j, d.Any(), rails[i*64+j])
			}
		}
	}
	for _, v := range []pgtype.Bits{{Valid: true}, {Valid: true, Bytes: []byte{255}, Len: 3}} {
		var got pgtype.Bits
		if err := db.QueryRow(t.Context(), "SELECT $1::varbit", v).Scan(&got); err != nil {
			t.Fatal(err)
		}
		var d record.Diff[switches]
		record.Compare(&d, field, v, got, pgdb.Equal)
		if d.Any() {
			t.Errorf("round trip changed %#v to %#v", v, got)
		}
	}
}

// Match Stockroom's native JSON selector. Rails lets find_by_sql return
// both editable records and partial records with uninitialized attributes.
func TestRailsNativeProductRevision(t *testing.T) {
	_, out := railsComparison(t, `
class Product < ActiveRecord::Base; end
Product.connection.execute(<<~SQL)
  CREATE TEMP TABLE products(id bigint PRIMARY KEY, name text, inventory_count integer, lock_version bigint DEFAULT 0);
  INSERT INTO products(id,name,inventory_count) VALUES (1,'Sam''s tea',4),(2,'Coffee',0)
SQL
names = ["Sam's tea", "Sam's tea"].to_json
sql = "SELECT * FROM products WHERE name IN (SELECT jsonb_array_elements_text(?::jsonb))"
row = Product.find_by_sql([sql, names]).sole
older = Product.find_by_sql([sql, names]).sole
row.inventory_count += 1
raise unless row.changes == { "inventory_count" => [4,5] }
row.save!
begin
  older.update!(inventory_count: 6)
  raise "stale revision accepted"
rescue ActiveRecord::StaleObjectError
end
partial = Product.find_by_sql("SELECT id,name,lock_version FROM products WHERE id=1").sole
begin
  partial[:inventory_count]
  raise "missing column had a value"
rescue ActiveModel::MissingAttributeError
end
print JSON.generate(Product.order(:id).pluck(:id, :inventory_count, :lock_version))
`)
	if string(out) != "[[1,5,1],[2,0,0]]" {
		t.Fatal(string(out))
	}
}
