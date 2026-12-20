package arel

import "errors"

// FrameBound is one endpoint of an inclusive window frame.
type FrameBound struct {
	kind   boundKind
	offset int
}

// SQL orders the categories, not the offsets. For example, 1 PRECEDING
// through 2 PRECEDING is legal and produces an empty frame.
type boundKind uint8

const (
	firstRow boundKind = iota + 1
	preceding
	currentRow
	following
	lastRow
)

func UnboundedPreceding() FrameBound { return FrameBound{kind: firstRow} }
func Preceding(n int) FrameBound     { return FrameBound{preceding, n} }
func CurrentRow() FrameBound         { return FrameBound{kind: currentRow} }
func Following(n int) FrameBound     { return FrameBound{following, n} }
func UnboundedFollowing() FrameBound { return FrameBound{kind: lastRow} }

type windowFrame struct {
	unit       string
	start, end FrameBound
}

// RowsBetween counts individual rows. Order by a unique key to break ties.
func (w Window[T]) RowsBetween(start, end FrameBound) Window[T] {
	w.core.frame = windowFrame{"ROWS", start, end}
	return w
}

// RangeBetween counts distances in the ordering value. Integer offsets
// require a single numeric ordering term. Tied values share a frame.
func (w Window[T]) RangeBetween(start, end FrameBound) Window[T] {
	w.core.frame = windowFrame{"RANGE", start, end}
	return w
}

// GroupsBetween counts groups of rows tied on all ordering terms.
func (w Window[T]) GroupsBetween(start, end FrameBound) Window[T] {
	w.core.frame = windowFrame{"GROUPS", start, end}
	return w
}

func (b FrameBound) bounded() bool { return b.kind == preceding || b.kind == following }

func (f windowFrame) appendSQL(c *compiler, orders int) {
	if c.err != nil {
		return
	}
	a, b := f.start, f.end
	switch {
	case !f.validBounds():
		c.err = errors.New("arel: invalid window frame bounds")
	case a.offset < 0 || b.offset < 0:
		c.err = errors.New("arel: negative window frame offset")
	case f.unit == "RANGE" && (a.bounded() || b.bounded()) && orders != 1:
		c.err = errors.New("arel: RANGE offset requires one ordering term")
	case f.unit == "GROUPS" && orders == 0:
		c.err = errors.New("arel: GROUPS requires an order")
	default:
		c.WriteString(f.unit + " BETWEEN ")
		a.appendSQL(c)
		c.WriteString(" AND ")
		b.appendSQL(c)
	}
}

func (b FrameBound) appendSQL(c *compiler) {
	switch b.kind {
	case firstRow:
		c.WriteString("UNBOUNDED PRECEDING")
	case lastRow:
		c.WriteString("UNBOUNDED FOLLOWING")
	case currentRow:
		c.WriteString("CURRENT ROW")
	case preceding:
		c.bind(b.offset)
		c.WriteString(" PRECEDING")
	case following:
		c.bind(b.offset)
		c.WriteString(" FOLLOWING")
	}
}

func (f windowFrame) validBounds() bool {
	a, b := f.start, f.end
	return a.kind != 0 && b.kind != 0 && a.kind != lastRow && b.kind != firstRow && a.kind <= b.kind
}
