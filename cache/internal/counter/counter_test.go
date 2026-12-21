package counter

import (
	"context"
	"errors"
	"testing"
	"time"
)

type listener struct {
	t    *testing.T
	seen int
}

func (l *listener) Counter(_ context.Context, kind string, start time.Time, wrote bool, err error) {
	l.seen++
	if kind != "delete" || start.IsZero() || wrote || !errors.Is(err, context.Canceled) {
		l.t.Fatal(kind, start, wrote, err)
	}
}

func TestReport(t *testing.T) {
	probe := &listener{t: t}
	ctx := context.WithValue(t.Context(), Key{}, probe)
	var changed bool
	var err error
	report := Report(ctx, "delete")
	err = context.Canceled
	report(&changed, &err)
	Report(t.Context(), "write")(&changed, &err)
	if probe.seen != 1 {
		t.Fatal(probe.seen)
	}
}

func TestKind(t *testing.T) {
	if Adjust.Kind(-1) != "decrement" || Adjust.Kind(0) != "increment" || Replace.Kind(-1) != "write" || Initialize.Kind(1) != "write" {
		t.Fatal("incorrect change kind")
	}
}

func TestWindowPrecision(t *testing.T) {
	for _, ttl := range []time.Duration{-1, 0, time.Nanosecond, time.Microsecond} {
		if (ValidateTTL(ttl) == nil) != (ttl == 0 || ttl >= time.Microsecond) {
			t.Fatal(ttl)
		}
	}
}
