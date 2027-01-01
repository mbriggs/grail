package record

import "testing"

func TestRowPageLinks(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		page interface {
			Previous() int64
			Next() int64
		}
		previous, next int64
	}{
		"only page":            {RowPage[int]{Rows: []int{1}, Number: 1}, 0, 0},
		"empty list":           {RowPage[int]{Number: 1}, 0, 0},
		"first of two":         {RowPage[int]{Rows: []int{1}, Number: 1, More: true}, 0, 2},
		"last of three":        {RowPage[int]{Rows: []int{1}, Number: 3}, 2, 0},
		"past the end":         {RowPage[int]{Number: 9}, 1, 0},
		"numbered":             {PageOf(2, 10, 25), 1, 3},
		"the last of numbered": {PageOf(3, 10, 25), 2, 0},
		"none numbered":        {PageOf(1, 10, 0), 0, 0},
	} {
		if p, n := tt.page.Previous(), tt.page.Next(); p != tt.previous || n != tt.next {
			t.Errorf("%s: %d and %d", name, p, n)
		}
	}
}
