package recordgen

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"grail/schema"
)

// Rails emits datetime(6) for t.timestamps. Keep the original SQL
// declaration in the catalog. Precision does not constrain SQLite storage.
var sqliteTimestamp = regexp.MustCompile(`^(DATETIME|TIMESTAMP)\s*\(\s*[0-9]+\s*\)$`)

// SQLite INTEGER has a signed 64-bit domain independent of the declared width.
// NUMERIC and untyped columns can hold values of several storage classes.
func sqliteType(c schema.Column) string {
	switch c.Type {
	case "BOOLEAN", "BOOL":
		return "bool"
	case "DATE", "DATETIME", "TIMESTAMP":
		return "time.Time"
	case "ANY", "":
		return "any"
	}
	switch {
	case sqliteTimestamp.MatchString(c.Type):
		return "time.Time"
	case strings.Contains(c.Type, "INT"):
		return "int64"
	case strings.Contains(c.Type, "CHAR"), strings.Contains(c.Type, "CLOB"), strings.Contains(c.Type, "TEXT"):
		return "string"
	case strings.Contains(c.Type, "BLOB"):
		return "[]byte"
	case strings.Contains(c.Type, "REAL"), strings.Contains(c.Type, "FLOA"), strings.Contains(c.Type, "DOUB"):
		return "float64"
	}
	return "any"
}

// SQLite applies TEXT affinity after evaluating the literal. Quoted
// digits keep leading zeros. Unquoted integers and booleans do not.
func sqliteTextDefault(sql string) (string, bool) {
	switch {
	case strings.HasPrefix(sql, "'"):
		return quotedLiteral(sql)
	case strings.HasPrefix(sql, `"`):
		return delimitedLiteral(sql, `"`)
	case strings.EqualFold(sql, "true"):
		return "1", true
	case strings.EqualFold(sql, "false"):
		return "0", true
	default:
		return integerDefault("int64", sql)
	}
}

// Dynamic fields must hold database/sql's concrete types. In particular,
// a bare integer in an interface initializer would become a Go int.
func sqliteDynamicDefault(sql string, numeric bool) (string, bool) {
	if value, ok := blobDefault(sql); ok {
		return value, true
	}
	if strings.HasPrefix(sql, "'") || strings.HasPrefix(sql, `"`) {
		value, ok := sqliteTextDefault(sql)
		if !ok {
			return "", false
		}
		sql = strings.Trim(value, " \t\n\v\f\r")
		if !numeric || !floatText.MatchString(sql) {
			return strconv.Quote(value), true
		}
	}
	if n, ok := sqliteTextDefault(sql); ok {
		return "int64(" + n + ")", true
	}
	if !floatText.MatchString(sql) {
		return "", false
	}
	f, err := strconv.ParseFloat(sql, 64)
	if err != nil {
		return "", false
	}
	// NUMERIC affinity stores integral reals as integers, except at the
	// signed bounds where a rounded float cannot identify the exact integer.
	if numeric && f > math.MinInt64 && f < math.MaxInt64 && math.Trunc(f) == f {
		return "int64(" + strconv.FormatInt(int64(f), 10) + ")", true
	}
	return "float64(" + strconv.FormatFloat(f, 'g', -1, 64) + ")", true
}

type sqliteBackend struct{}

func (sqliteBackend) column(c schema.Column) columnType {
	field := sqliteType(c)
	typ := columnType{scalar: field, version: field == "int64", date: c.Type == "DATE", timestamp: field == "time.Time" && c.Type != "DATE", ordered: field == "time.Time"}
	if field == "string" {
		typ.textColumn = "SQLiteText"
	}
	// Generated DATE keys use the same calendar string as Find. A stored
	// date or boolean can have other spellings, so keep them out of cursors.
	typ.cursor = field != "time.Time" && field != "bool"
	typ.identity = typ.cursor || typ.date
	if field == "int64" || field == "float64" {
		typ.sum, typ.average = field, "float64"
	}
	return typ
}

func (sqliteBackend) source(t schema.Table) string { return "relation" + singular(t) + "()" }

func (sqliteBackend) runtime() string                   { return "sqlite" }
func (b sqliteBackend) storeArgs(t schema.Table) string { return "," + b.source(t) }

func (sqliteBackend) relation(g *generator, t schema.Table, model, name, fields, values string) {
	g.imports["grail/record/sqlite"] = true
	var names, dest []string
	for _, c := range t.Columns {
		names = append(names, c.Name)
		dest = append(dest, "&row."+GoName(c.Name))
	}
	// Construct targets from their scanner alone. Referring to the global
	// table here would introduce initialization cycles for inverse edges.
	fmt.Fprintf(&g.body, "func relation%s() sqlite.Relation[%s]{return sqlite.From[%s](%q,%q,%#v,func(row *%s) []any{return []any{%s}}).WithBatchSchema(&batches%s)%s}\n", model, model, model, t.Schema, t.Name, names, model, strings.Join(dest, ","), model, snapshotOption(t))
	fmt.Fprintf(&g.body, "type table%s struct {\nsqlite.Relation[%s]\n%s}\nvar %s = table%s{\nRelation:relation%s(),\n%s}\n\n", model, model, fields, name, model, model, values)
}
