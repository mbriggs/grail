// Package catalogsql marks trusted SQL obtained from database catalogs.
package catalogsql

// Target is a conflict inference clause read from a trusted database catalog.
// Its internal import path prevents applications from constructing raw targets.
type Target struct{ sql string }

func Trusted(sql string) Target { return Target{sql: sql} }
func (t Target) SQL() string    { return t.sql }
