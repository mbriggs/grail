package arel

import (
	"errors"
	"math"
)

// Lag reads v from offset rows earlier in the partition. An optional
// fallback replaces a missing row only. A present NULL stays NULL.
func Lag[T, V any](v Value[T, V], offset int, fallback ...V) Expr[T, V] {
	return offsetValue("lag", v, offset, fallback)
}

// Lead reads v from offset rows later in the partition. As with Lag,
// zero selects the current row and the offset must be nonnegative.
func Lead[T, V any](v Value[T, V], offset int, fallback ...V) Expr[T, V] {
	return offsetValue("lead", v, offset, fallback)
}

func offsetValue[T, V any](name string, v Value[T, V], offset int, fallback []V) Expr[T, V] {
	e := requiredExpr(v)
	if offset < 0 || offset > math.MaxInt32 || len(fallback) > 1 {
		return Expr[T, V]{write: invalidOffset}
	}
	args := []node{e.write, value(offset)}
	if len(fallback) == 1 {
		args = append(args, e.param(fallback[0]))
	}
	return e.inherit(Expr[T, V]{write: callNode("", name, args)})
}

func invalidOffset(c *compiler, _ string) {
	if c.err == nil {
		c.err = errors.New("arel: lag and lead require a nonnegative 32-bit offset and at most one default")
	}
}
