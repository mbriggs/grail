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
