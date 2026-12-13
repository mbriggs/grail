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

	"grail/record"
)

// Compare reference semantics after a JSON boundary. The applications use
// different envelopes and select their loaders in different ways.
func TestRailsArguments(t *testing.T) {
	t.Parallel()
	root := os.Getenv("GRAIL_RAILS_ROOT")
	if root == "" {
		t.Skip("set GRAIL_RAILS_ROOT for the live Active Job comparison")
	}
	ctx := t.Context()
	cmd := exec.CommandContext(ctx, "ruby", "-I"+filepath.Join(root, "activesupport/lib"), "-I"+filepath.Join(root, "activejob/lib"), "-e", `
require "active_job"
require "active_job/arguments"
require "globalid"
require "json"
GlobalID.app="test"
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
	want, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(want))
	}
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
		err = LoadMany(ctx, nil, restored, lookup)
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
	root := os.Getenv("GRAIL_RAILS_ROOT")
	if root == "" {
		t.Skip("set GRAIL_RAILS_ROOT for the live Active Job comparison")
	}
	loc, err := time.LoadLocation("America/Toronto")
	check(t, err)
	a := ZonedTime{time.Date(2025, 11, 2, 5, 30, 0, 123456789, time.UTC).In(loc)}
	b := ZonedTime{a.Add(time.Hour)}
	ranges := []Range[ZonedTime]{{Begin: &a, End: &b, ExcludeEnd: true}, {Begin: &b}, {End: &a}}
	data, err := marshalPayload(ranges)
	check(t, err)
	cmd := exec.CommandContext(t.Context(), "ruby", "-I"+filepath.Join(root, "activesupport/lib"), "-I"+filepath.Join(root, "activejob/lib"), "-e", `
require "active_job"
require "active_job/arguments"
require "globalid"
require "active_support/core_ext/time"
require "json"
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
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	var restored []Range[ZonedTime]
	check(t, unmarshalPayload(out, &restored))
	got, err := marshalPayload(restored)
	check(t, err)
	if !bytes.Equal(got, data) {
		t.Fatalf("Rails %s Grail %s", got, data)
	}
}
