package reporttest

import (
	"context"
	"testing"
	"time"

	"github.com/mbriggs/grail/calendar"
)

type Window struct {
	Start  calendar.ZonedTime
	Period calendar.Duration `json:",omitzero"`
}

// Stored was serialized before calendar owned ZonedTime.
const Stored = `{"Start":{"value":"2025-11-02T06:30:00.123456789Z","time_zone":"America/Toronto"}}`

type Handler = func(context.Context, int64, Window) error

// Queue starts with Stored pending and dispatches one report per poll.
type Queue struct {
	Enqueue func(Window) error
	Poll    func(context.Context) (bool, error)
}

// Windows checks the closing instant and local fields after a queue round trip.
func Windows(t *testing.T, setup func(Handler) Queue) {
	t.Helper()
	zone, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	start := func(y int, m time.Month, d, h, min, ns int) calendar.ZonedTime {
		return calendar.ZonedTime{Time: time.Date(y, m, d, h, min, 0, ns, zone)}
	}
	spring := start(2025, 3, 8, 1, 30, 0)
	beforeGap := start(2025, 3, 8, 3, 30, 0)
	fall := start(2025, 11, 2, 0, 0, 0)
	january := start(2024, 1, 30, 12, 0, 123456789)
	day, hours, month := calendar.Days(1), calendar.Hours(2), calendar.Months(1)
	halfMonth, err := calendar.ParseISO8601("P0.5M")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		start  calendar.ZonedTime
		want   string
		period calendar.Duration
	}{
		{start: spring, period: day.Add(hours), want: "2025-03-09T04:30:00-04:00"},
		{start: spring, period: hours.Add(day), want: "2025-03-09T03:30:00-04:00"},
		{start: beforeGap, period: day.Sub(hours), want: "2025-03-09T00:30:00-05:00"},
		{start: beforeGap, period: hours.Neg().Add(day), want: "2025-03-09T01:30:00-05:00"},
		{start: fall, period: day.Sub(calendar.Hours(24)), want: "2025-11-02T01:00:00-04:00"},
		{start: fall, period: day, want: "2025-11-03T00:00:00-05:00"},
		{start: fall, period: calendar.Hours(24), want: "2025-11-02T23:00:00-05:00"},
		{start: fall, period: day.Add(hours), want: "2025-11-03T02:00:00-05:00"},
		{start: fall, period: hours.Add(day), want: "2025-11-03T01:00:00-05:00"},
		{start: january, period: month.Scale(2), want: "2024-03-30T12:00:00.123456789-04:00"},
		{start: january, period: halfMonth.Scale(3), want: "2024-02-29T12:00:00.123456789-05:00"},
		{start: january, period: month.Scale(-2), want: "2023-11-30T12:00:00.123456789-05:00"},
		{start: january, period: month.Sub(day), want: "2024-02-28T12:00:00.123456789-05:00"},
		{start: january, period: day.Neg().Add(month), want: "2024-02-29T12:00:00.123456789-05:00"},
		{start: january, period: day.Add(month), want: "2024-02-29T12:00:00.123456789-05:00"},
		{start: january, period: month.Add(day), want: "2024-03-01T12:00:00.123456789-05:00"},
		{start: start(2049, 1, 1, 1, 30, 0), period: calendar.Months(-2), want: "2048-11-01T01:30:00-05:00"},
	}
	ctx := t.Context()
	var got []string
	var wantPeriod calendar.Duration
	handle := func(_ context.Context, _ int64, r Window) error {
		// Two windows can have the same nominal size but different end times.
		order, err := r.Period.Compare(wantPeriod)
		if err != nil || order != 0 {
			t.Fatalf("window %d changed size: %v, %v", len(got), order, err)
		}
		end, err := r.Period.Since(r.Start.Time)
		if err != nil {
			return err
		}
		if end.Location().String() != zone.String() {
			t.Errorf("lost reporting zone: %v", end)
		}
		got = append(got, end.Format(time.RFC3339Nano))
		return nil
	}
	queue := setup(handle)
	if worked, err := queue.Poll(ctx); err != nil || !worked || len(got) != 1 || got[0] != "2025-11-02T01:30:00.123456789-05:00" {
		t.Fatalf("stored report: worked=%t results=%v err=%v", worked, got, err)
	}
	got = nil
	for i, c := range cases {
		wantPeriod = c.period
		if err := queue.Enqueue(Window{c.start, c.period}); err != nil {
			t.Fatal(err)
		}
		if worked, err := queue.Poll(ctx); err != nil || !worked || len(got) != i+1 {
			t.Fatalf("window %d: worked=%t results=%v err=%v", i, worked, got, err)
		}
		if got[i] != c.want {
			t.Errorf("window %d: got %s, want %s", i, got[i], c.want)
		}
	}
}
