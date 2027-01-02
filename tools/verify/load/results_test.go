package load

import (
	"strings"
	"testing"
	"time"
)

// good is a run that meets every limit, 100 times over.
func good() *Results {
	r := &Results{}
	for _, l := range limits {
		for range 100 {
			r.Took(l.name, time.Millisecond)
		}
	}
	for range 10 {
		r.Sizes(100<<20, 50<<20, 10<<20)
	}
	return r
}

func manyTimes(r *Results, n int) {
	for range n {
		r.Took("list", time.Millisecond)
	}
}

func TestReport(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*Results)
		want   string
		missed int
	}{
		"good":             {func(*Results) {}, "ok", 0},
		"one slow in 100":  {func(r *Results) { r.Took("list", time.Hour) }, "3600000.0ms", 0},
		"two slow in 100":  {func(r *Results) { r.Took("list", time.Second); r.Took("list", time.Second) }, "1000.0ms  100.0ms MISSED", 1},
		"nothing measured": {func(r *Results) { delete(r.times, "edit") }, "edit                              0 MISSED", 1},
		"a failure":        {func(r *Results) { r.Failed("lost"); r.Failed("lost") }, "2 times: lost MISSED", 1},
		"late once":        {func(r *Results) { manyTimes(r, 200); r.Late("late at 12") }, "1 times: late at 12\n", 0},
		"often late":       {func(r *Results) { r.Late("late at 12"); r.Late("late at 13") }, "late client                  2 of 900 MISSED", 1},
		"too big":          {func(r *Results) { r.web = []int64{300 << 20, 300 << 20, 300 << 20, 300 << 20, 300 << 20} }, "300 MB, limit 256 MB MISSED", 1},
		"big for a while":  {func(r *Results) { r.web[5] = 300 << 20 }, "300 MB, limit 256 MB MISSED", 1},
		"growing":          {func(r *Results) { r.web = append(r.web[:6], 120<<20, 120<<20, 120<<20, 120<<20) }, "100 MB to 120 MB MISSED", 1},
		"unmeasured size":  {func(r *Results) { r.web = nil }, "only 0 memory samples MISSED", 1},
		"no worker":        {func(r *Results) { r.worker = 0 }, "worker memory                0 MB, limit 128 MB MISSED", 1},
		"a large log":      {func(r *Results) { r.Sizes(100<<20, 50<<20, 65<<20) }, "65 MB, limit 64 MB MISSED", 1},
	} {
		r := good()
		c.change(r)
		var out strings.Builder
		missed, err := r.Report(&out)
		if err != nil || missed != c.missed || !strings.Contains(out.String(), c.want) {
			t.Errorf("%s: missed %d, want %d\n%s", name, missed, c.missed, out.String())
		}
	}
}
