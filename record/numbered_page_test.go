package record

import (
	"math"
	"testing"
)

func TestPageOf(t *testing.T) {
	for _, tc := range []struct{ number, size, matching, page, pages, offset int64 }{
		{1, 25, 0, 1, 1, 0},
		{0, 25, 10, 1, 1, 0},
		{-3, 25, 26, 1, 2, 0},
		{2, 25, 25, 1, 1, 0},
		{2, 25, 26, 2, 2, 25},
		{9, 25, 75, 3, 3, 50},
		{math.MaxInt64, 25, 76, 4, 4, 75},
		{math.MaxInt64, 1, math.MaxInt64, math.MaxInt64, math.MaxInt64, math.MaxInt64 - 1},
		{math.MaxInt64, math.MaxInt64, math.MaxInt64, 1, 1, 0},
		{1, 10, -1, 1, 1, 0},
		{2, 0, 3, 2, 3, 1},
	} {
		if p := PageOf(tc.number, tc.size, tc.matching); p.Number != tc.page || p.Pages != tc.pages || p.Offset != tc.offset {
			t.Errorf("%+v: %+v", tc, p)
		}
	}
}
