package record_test

import (
	"testing"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
)

func TestTemporalDiff(t *testing.T) {
	type item struct{}
	stamp := arel.Column[*item, time.Time]("at")
	before := time.Date(2024, 2, 29, 10, 20, 30, 0, time.UTC)
	after := before.Add(time.Hour)
	var d record.Diff[item]
	record.Compare(&d, record.DateField(stamp), before, after)
	if d.Any() {
		t.Fatal("clock changed a date")
	}
	record.Compare(&d, stamp, before, before.In(time.FixedZone("EST", -5*60*60)))
	if d.Any() {
		t.Fatal("another zone changed an instant")
	}
	record.Compare(&d, record.WallTimeField(stamp), before, before.In(time.FixedZone("EST", -5*60*60)))
	if d.Any() {
		t.Fatal("an older generated record compares the clock")
	}
	record.Compare(&d, stamp, before, after)
	if !d.Any() {
		t.Fatal("lost an edited time")
	}
}
