package ast

import "time"

// DateLiteral encodes SQLite days as text. PostgreSQL receives the original time.Time
// so pgx can encode it for its native DATE type.
func DateLiteral(at time.Time) Node {
	day, native := Value(at.Format(time.DateOnly)), Value(at)
	return func(c *Compiler, s string) {
		if c.dialect == SQLite {
			day(c, s)
		} else {
			native(c, s)
		}
	}
}
