package sqlite

import (
	"database/sql"
	"testing"
	"time"
)

func TestProjectedTime(t *testing.T) {
	var stamp time.Time
	var ptr *time.Time
	dest := scanDestinations([]any{&stamp, &ptr})
	for _, src := range []any{"2025-02-11", []byte("2025-02-11 00:00:00"), "2025-02-11T02:00:00+02:00", "2025-02-11 00:00:00 +0000 UTC", time.Date(2025, 2, 11, 0, 0, 0, 0, time.UTC)} {
		for _, d := range dest {
			if err := d.(sql.Scanner).Scan(src); err != nil {
				t.Fatal(err)
			}
		}
		if ptr == nil || !stamp.Equal(*ptr) || !stamp.Equal(time.Date(2025, 2, 11, 0, 0, 0, 0, time.UTC)) {
			t.Fatal(src, stamp, ptr)
		}
	}
	if err := dest[1].(sql.Scanner).Scan(nil); err != nil || ptr != nil {
		t.Fatal(ptr, err)
	}
	for _, src := range []any{nil, "2025-02-30", "bad", int64(100)} {
		if err := dest[0].(sql.Scanner).Scan(src); err == nil {
			t.Fatal("accepted", src)
		}
	}
}

func TestTimeDestinations(t *testing.T) {
	var stamp time.Time
	var ptr *time.Time
	dest := []any{(*time.Time)(nil), (**time.Time)(nil), &stamp, &ptr}
	allocs := testing.AllocsPerRun(100, func() {
		dest[2], dest[3] = &stamp, &ptr
		scanDestinations(dest)
	})
	if dest[0] != (*time.Time)(nil) || dest[1] != (**time.Time)(nil) {
		t.Fatal("nil scan pointer hidden from database/sql")
	}
	if allocs != 0 {
		t.Fatalf("wrapping two scan targets allocated %v times", allocs)
	}
}

func TestDriverTimestamp(t *testing.T) {
	want := time.Date(2025, 2, 11, 0, 0, 0, 123456789, time.UTC)
	for _, s := range []string{
		"2025-02-10 19:00:00.123456789 -0500 EST m=+0.123456789",
		"2025-02-11 00:00:00.123456789 +0000 UTC m=-12345.000000001",
		"2025-02-11 05:45:00.123456789 +0545 +0545 m=+0.000000000",
		want.In(time.FixedZone("", -12600)).String(),
	} {
		var got timestamp
		if err := got.Scan(s); err != nil || !time.Time(got).Equal(want) {
			t.Errorf("scan %q: %v, %v", s, time.Time(got), err)
		}
	}
	for _, s := range []string{
		"2025-02-11 m=+0.000000000",
		"2025-02-11 00:00:00 m=+0.000000000",
		"2025-02-11 00:00:00 +0000 UTC m=+1",
		"2025-02-11 00:00:00 +0000 UTC m=+0.000000000 junk",
		"2025-02-11 00:00:00 +0000 UTC m=oops",
	} {
		if err := new(timestamp).Scan(s); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
}

func FuzzDriverTimestamp(f *testing.F) {
	f.Add(int64(-1), int32(999999999), int16(-210))
	f.Add(int64(0), int32(0), int16(0))
	f.Add(int64(1735689600), int32(123456000), int16(345))
	f.Fuzz(func(t *testing.T, sec int64, ns int32, minutes int16) {
		// Keep the year within the four-digit SQL range. Go's string
		// representation preserves zone offsets down to the minute.
		loc := time.FixedZone("", int(minutes%841)*60)
		want := time.Unix(sec%60000000000, int64(ns)).In(loc)
		for _, suffix := range []string{"", " m=+123.000000001"} {
			text := want.String() + suffix
			got, err := parseTimestamp(text)
			if err != nil || !got.Equal(want) {
				t.Fatalf("scan %q: %v, %v", text, got, err)
			}
		}
	})
}
