package jobrun

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
)

// Count positions from the first endpoint through the field boundary.
// Compare sets, allowing the stored list to use any ordering.
func TestRecurringWrappedFields(t *testing.T) {
	t.Parallel()
	for _, field := range []struct{ index, min, max int }{
		{0, 0, 59}, {1, 0, 59}, {2, 0, 23}, {3, 1, 31}, {3, -31, -1}, {4, 1, 12},
	} {
		for first := field.min + 1; first <= field.max; first++ {
			for last := field.min; last < first; last++ {
				for _, step := range []int{1, 2, 7, 61} {
					fields := strings.Fields("0 0 0 * * *")
					fields[field.index] = fmt.Sprintf("%d-%d/%d", first, last, step)
					spec := strings.Join(fields, " ")
					got, err := normalizeSchedule(spec)
					if err != nil {
						t.Fatal(err)
					}
					var mask, want uint64
					for _, part := range strings.Split(strings.Fields(got)[field.index], ",") {
						n, err := strconv.Atoi(part)
						if err != nil {
							t.Fatal(err)
						}
						if n < field.min || n > field.max {
							t.Fatal(spec, got)
						}
						mask |= 1 << (n - field.min)
					}
					for n := field.min; n <= field.max; n++ {
						distance := n - first
						if n <= last {
							distance = field.max - first + 1 + n - field.min
						}
						if distance >= 0 && distance%step == 0 {
							want |= 1 << (n - field.min)
						}
					}
					if mask != want {
						t.Fatalf("%s became %s, mask %b want %b", spec, got, mask, want)
					}
				}
			}
		}
	}
	for _, spec := range []string{"60-1 * * * *", "0 25-1 * * *", "0 9 31-0 * *", "0 9 -3-1 * *", "0 9 -32--1 * *", "0 9 * 13-2 *", "0 9 * DEC-FEB/0 *", "0 9 * MON-JAN *"} {
		if _, err := ParseSchedule(spec, ""); err == nil {
			t.Fatal("accepted", spec)
		}
	}
}
