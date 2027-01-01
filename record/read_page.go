package record

import (
	"context"
	"errors"
	"math"
	"slices"

	"github.com/mbriggs/grail/internal/sqlcore"
)

// RowPage is one page of a list, without the number of pages there are. Number starts at 1.
type RowPage[T any] struct {
	Rows   []T
	Number int64
	More   bool // There's at least one row after these.
}

// ReadPage reads one page of the query, and one row more to see whether another page follows. It
// doesn't count the rows. Use Count and PageOf for a list that shows how many pages there are.
//
// Order the query by a column without duplicates, or end with the ID. A row that's added or
// deleted between two requests moves the others, so a reader can meet a row twice or miss one.
// A number below 1 reads the first page, and one past the end gives a page without rows. So does
// one that would skip more than a million rows, because the database reads every row it skips, and
// anyone can put a number in an address. To go through a whole table, use FindEach.
func (q Relation[T]) ReadPage(ctx context.Context, db DB, number int64, size int) (RowPage[T], error) {
	if size < 1 || size == math.MaxInt {
		return RowPage[T]{}, errors.New("record: a page needs a size")
	}
	page := RowPage[T]{Number: max(number, 1)}
	if page.Number-1 > int64(mostSkipped/size) {
		return page, nil
	}
	// Load related records only after the extra row is gone. A limit of the query still holds.
	bare := q
	bare.loading = loading[T]{}
	var err error
	if bare.query, err = sqlcore.Slice(q.query, int(page.Number-1)*size, size+1); err != nil {
		return RowPage[T]{}, err
	}
	rows, err := bare.All(ctx, db)
	if err != nil {
		return RowPage[T]{}, err
	}
	page.More = len(rows) > size && page.Number <= int64(mostSkipped/size)
	page.Rows = slices.Clip(rows[:min(len(rows), size)])
	if err := q.loading.Populate(ctx, db, page.Rows); err != nil {
		return RowPage[T]{}, err
	}
	return page, nil
}

const mostSkipped = 1_000_000

// Previous is the number of the page before this one, or 0 on the first. Past the end of the
// list it's the first page, since the one before might be empty too.
func (p RowPage[T]) Previous() int64 {
	if p.Number <= 1 {
		return 0
	}
	if len(p.Rows) == 0 {
		return 1
	}
	return p.Number - 1
}

// Next is the number of the page after this one, or 0 on the last.
func (p RowPage[T]) Next() int64 {
	if p.More {
		return p.Number + 1
	}
	return 0
}
