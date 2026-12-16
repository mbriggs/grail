package job

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/mbriggs/grail/calendar"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record"
)

func railsArguments(t *testing.T, input []byte, script string) []byte {
	t.Helper()
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	ctx := t.Context()
	cmd := exec.CommandContext(ctx, "ruby", "-I"+filepath.Join(root, "activesupport/lib"), "-I"+filepath.Join(root, "activejob/lib"), "-e", `
require "active_job"
require "active_job/arguments"
require "globalid"
require "json"
GlobalID.app="test"
`+script)
	cmd.Stdin = bytes.NewReader(input)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	return out
}

// Compare reference semantics after a JSON boundary. The applications use
// different envelopes and select their loaders in different ways.
func TestRailsArguments(t *testing.T) {
	t.Parallel()
	want := railsArguments(t, nil, `
class Person
  include GlobalID::Identification
  attr_reader :id
  def initialize(id); @id=id; end
  def self.where(id:)
    raise "unavailable" if id.include?("500")
    id.reject { |key| key=="404" }.map { |key| new(key.to_i) }
  end
end
[[2,1,2],[1,404],[1,500]].each do |ids|
  args=ActiveJob::Arguments.serialize([ids.map { |id| Person.new(id) }])
  begin
    rows=ActiveJob::Arguments.deserialize(JSON.parse(JSON.generate(args))).first
    puts JSON.generate([rows.map(&:id), rows.first.equal?(rows.last)])
  rescue ActiveJob::DeserializationError::RecordNotFound
    puts "missing"
  rescue ActiveJob::DeserializationError
    puts "unavailable"
  end
end
`)
	var got bytes.Buffer
	lookup := func(ctx context.Context, db record.DB, ids []int64) (map[int64]*int64, error) {
		m := map[int64]*int64{}
		for _, id := range ids {
			if id == 500 {
				return nil, errors.New("unavailable")
			}
			if id != 404 {
				m[id] = &id
			}
		}
		return m, nil
	}
	for _, ids := range [][]int64{{2, 1, 2}, {1, 404}, {1, 500}} {
		var refs []Reference[int64, int64]
		for _, id := range ids {
			refs = append(refs, Ref[int64](id))
		}
		data, err := marshalPayload(refs)
		check(t, err)
		var restored []Reference[int64, int64]
		check(t, unmarshalPayload(data, &restored))
		err = LoadMany(t.Context(), nil, restored, lookup)
		switch {
		case errors.Is(err, ErrRecordNotFound):
			got.WriteString("missing\n")
		case err != nil:
			got.WriteString("unavailable\n")
		default:
			var loaded []int64
			for _, ref := range restored {
				loaded = append(loaded, *ref.Record)
			}
			check(t, json.NewEncoder(&got).Encode([]any{loaded, restored[0].Record == restored[len(restored)-1].Record}))
		}
	}
	if !bytes.Equal(want, got.Bytes()) {
		t.Fatalf("Rails %sGrail %s", want, got.String())
	}
}

// Rails stores the serializer class beside each value. Grail gets the type
// from the queue. Exercise the values across that difference in both directions.
func TestRailsZonedRange(t *testing.T) {
	t.Parallel()

	loc, err := time.LoadLocation("America/Toronto")
	check(t, err)
	a := calendar.ZonedTime{Time: time.Date(2025, 11, 2, 5, 30, 0, 123456789, time.UTC).In(loc)}
	b := calendar.ZonedTime{Time: a.Add(time.Hour)}
	ranges := []Range[calendar.ZonedTime]{{Begin: &a, End: &b, ExcludeEnd: true}, {Begin: &b}, {End: &a}}
	data, err := marshalPayload(ranges)
	check(t, err)
	out := railsArguments(t, data, `
require "active_support/core_ext/time"
a = Time.iso8601("2025-11-02T05:30:00.123456789Z").in_time_zone("America/Toronto")
b = a + 3600
expected = [(a...b), (b..), (..a)]
args = JSON.parse(STDIN.read)
args.each do |arg|
  arg["_aj_serialized"] = "ActiveJob::Serializers::RangeSerializer"
  arg.values_at("begin", "end").compact.each do |time|
    time["_aj_serialized"] = "ActiveJob::Serializers::TimeWithZoneSerializer"
  end
end
restored = ActiveJob::Arguments.deserialize(args)
raise "wrong instants or bounds" unless restored == expected
raise "lost zone" unless restored.first.begin.time_zone.tzinfo.name == "America/Toronto"
puts JSON.generate(ActiveJob::Arguments.serialize(expected))
`)
	var restored []Range[calendar.ZonedTime]
	check(t, unmarshalPayload(out, &restored))
	got, err := marshalPayload(restored)
	check(t, err)
	if !bytes.Equal(got, data) {
		t.Fatalf("Rails %s Grail %s", got, data)
	}
}

func TestRailsReportValues(t *testing.T) {
	t.Parallel()

	input, err := os.ReadFile("testdata/report_values.json")
	check(t, err)
	out := railsArguments(t, input, `
require "active_support/core_ext/time"
require "bigdecimal"
reports = JSON.parse(STDIN.read).map do |row|
  bounds = row.fetch("Days")
  a, b = bounds.values_at("begin", "end").map { |d| Date.iso8601(d) if d }
  [Range.new(a, b, bounds.fetch("exclude_end")), BigDecimal(row.fetch("Price"))]
end
wire = JSON.generate(ActiveJob::Arguments.serialize(reports))
restored = ActiveJob::Arguments.deserialize(JSON.parse(wire))
puts JSON.generate(restored.map do |days, price|
  raise "changed range" unless [days.begin, days.end].compact.all? { |d| d.instance_of?(Date) }
  raise "changed decimal" unless price.instance_of?(BigDecimal)
  {Days: {begin: days.begin&.iso8601, end: days.end&.iso8601, exclude_end: days.exclude_end?}, Price: price.to_s("F")}
end)
`)
	var expected bytes.Buffer
	check(t, json.Compact(&expected, input))
	if !bytes.Equal(bytes.TrimSpace(out), expected.Bytes()) {
		t.Fatalf("Rails %s want %s", out, input)
	}
}
