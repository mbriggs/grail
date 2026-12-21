package arel

import "github.com/mbriggs/grail/internal/sqlcore"

// EscapeLike quotes a literal for Like, including patterns on computed expressions.
func EscapeLike(value string) string { return sqlcore.EscapeLike(value) }
