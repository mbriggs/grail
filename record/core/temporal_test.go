package core_test

import (
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record/core"
	"testing"
	"time"
)

func TestTemporalDiff(t *testing.T) {
	type item struct{}
	stamp := arel.Column[*item, time.Time]("at")
	before := time.Date(2024, 2, 29, 10, 20, 30, 0, time.UTC)
	after := before.Add(time.Hour)
	var d core.Diff[item]
	core.Compare(&d, core.DateField(stamp), before, after)
	if d.Any() {
		t.Fatal("clock changed a date")
	}
	core.Compare(&d, core.WallTimeField(stamp), before, after)
	if !d.Any() {
		t.Fatal("lost wall time edit")
	}
}
