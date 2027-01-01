package record

// PageNumber is one page of a list. Number starts at 1, Pages is how many there are, and
// Offset is how many rows to skip.
type PageNumber struct{ Number, Pages, Offset int64 }

// PageOf finds the page that a visitor asked for, given how many rows fit on one and how
// many match. A number beyond the last page gives the last page, and an empty list has
// one page. A page holds at least one row.
func PageOf(number, size, matching int64) PageNumber {
	size = max(size, 1)
	pages := max(1, matching/size)
	if matching > size && matching%size != 0 {
		pages++
	}
	number = min(max(number, 1), pages)
	return PageNumber{Number: number, Pages: pages, Offset: (number - 1) * size}
}

// Previous is the number of the page before this one, or 0 on the first.
func (p PageNumber) Previous() int64 { return p.Number - 1 }

// Next is the number of the page after this one, or 0 on the last.
func (p PageNumber) Next() int64 {
	if p.Number < p.Pages {
		return p.Number + 1
	}
	return 0
}
