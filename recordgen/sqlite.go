package recordgen

import (
	"database/sql"
	"encoding/hex"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/mbriggs/grail/schema"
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

// Match database/sql scans for typed fields. Dynamic fields
// must keep the driver's concrete type, including int64 rather than int.
func sqliteValueDefault(literal, typ string, numeric bool) (string, bool) {
	value := sqliteLiteral(literal, numeric)
	if value == nil {
		return "", false
	}
	// BLOB affinity leaves text and numbers untouched. Match the byte
	// representation database/sql supplies when the row is scanned.
	switch typ {
	case "[]byte":
		var b sql.Null[[]byte]
		if err := b.Scan(value); err != nil {
			return "", false
		}
		value = b.V
	case "bool":
		var b sql.Null[bool]
		if err := b.Scan(value); err != nil {
			return "", false
		}
		return strconv.FormatBool(b.V), true
	}
	return sqliteConstant(value, typ)
}
func sqliteConstant(value any, typ string) (string, bool) {
	switch v := value.(type) {
	case string:
		if typ == "any" || typ == "string" {
			return strconv.Quote(v), true
		}
	case []byte:
		if typ == "any" || typ == "[]byte" {
			return "[]byte(" + strconv.Quote(string(v)) + ")", true
		}
	case int64:
		n := strconv.FormatInt(v, 10)
		switch typ {
		case "string":
			return strconv.Quote(n), true
		case "any":
			return "int64(" + n + ")", true
		case "int64", "float64":
			return n, true
		}
	case float64:
		n := strconv.FormatFloat(v, 'g', -1, 64)
		switch typ {
		case "any":
			return "float64(" + n + ")", true
		case "float64":
			return n, true
		}
	}
	return "", false
}

// Return the stored value after SQLite applies affinity. A nil result
// leaves the default to the database.
func sqliteLiteral(sql string, numeric bool) any {
	if len(sql) >= 3 && (sql[0] == 'x' || sql[0] == 'X') && sql[1] == '\'' && sql[len(sql)-1] == '\'' {
		b, err := hex.DecodeString(sql[2 : len(sql)-1])
		if err != nil {
			return nil
		}
		return b
	}
	if strings.HasPrefix(sql, "'") || strings.HasPrefix(sql, `"`) {
		value, ok := delimitedLiteral(sql, sql[:1])
		if !ok {
			return nil
		}
		sql = strings.Trim(value, " \t\n\v\f\r")
		if !numeric || !floatText.MatchString(sql) {
			return value
		}
	}
	if strings.EqualFold(sql, "true") {
		return int64(1)
	}
	if strings.EqualFold(sql, "false") {
		return int64(0)
	}
	return sqliteNumber(sql, numeric)
}

// SQLite interprets a hex integer as a signed 64-bit bit pattern before
// applying unary minus. Quoted hex and digit separators stay text under
// numeric affinity and never reach this parser.
func sqliteNumber(sql string, numeric bool) any {
	sign := ""
	if strings.HasPrefix(sql, "-") || strings.HasPrefix(sql, "+") {
		sign, sql = sql[:1], strings.TrimLeft(sql[1:], " \t\n\v\f\r")
	}
	if strings.HasPrefix(sql, "0x") || strings.HasPrefix(sql, "0X") {
		return sqliteHex(sql, sign)
	}
	sql = sign + sql
	if strings.Contains(sql, "_") {
		// ParseFloat checks that each separator falls between digits.
		// Parse the original digits as decimal to keep integers exact.
		if _, err := strconv.ParseFloat(sql, 64); err != nil {
			return nil
		}
		sql = strings.ReplaceAll(sql, "_", "")
	}
	if n, err := strconv.ParseInt(sql, 10, 64); err == nil {
		return n
	}
	if !floatText.MatchString(sql) {
		return nil
	}
	f, err := strconv.ParseFloat(sql, 64)
	if err != nil {
		return nil
	}
	// NUMERIC affinity stores integral reals as integers, except at the
	// signed bounds where a rounded float cannot identify the exact integer.
	if numeric && f > math.MinInt64 && f < math.MaxInt64 && math.Trunc(f) == f {
		return int64(f)
	}
	return f
}

type sqliteBackend struct{}

func (sqliteBackend) column(c schema.Column) columnType {
	field := sqliteType(c)
	typ := columnType{scalar: field, date: c.Type == "DATE", timestamp: field == "time.Time" && c.Type != "DATE", ordered: field == "time.Time"}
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
	g.imports["github.com/mbriggs/grail/record/sqlite"] = true
	var names, dest []string
	for _, c := range t.Columns {
		names = append(names, c.Name)
		dest = append(dest, "&row."+GoName(c.Name))
	}
	// Construct targets from their scanner alone. Referring to the global
	// table here would introduce initialization cycles for inverse edges.
	fmt.Fprintf(&g.body, "func relation%s() sqlite.Relation[%s]{return sqlite.%s[%s](%q,%q,%#v,func(row *%s) []any{return []any{%s}}).WithBatchSchema(&batches%s)%s}\n", model, model, sourceConstructor(t), model, t.Schema, t.Name, names, model, strings.Join(dest, ","), model, snapshotOption(t))
	fmt.Fprintf(&g.body, "type table%s struct {\nsqlite.Relation[%s]\n%s}\nvar %s = table%s{\nRelation:relation%s(),\n%s}\n\n", model, model, fields, name, model, model, values)
}

func sqliteHex(sql, sign string) any {
	bits, err := strconv.ParseUint(sql, 0, 64)
	// Go also permits an underscore immediately after the prefix.
	if err != nil || strings.HasPrefix(sql[2:], "_") {
		return nil
	}
	if sign == "-" {
		if bits == 1<<63 {
			return nil
		}
		//nolint:gosec // SQLite interprets hexadecimal literals as signed bit patterns.
		return -int64(bits)
	}
	//nolint:gosec // SQLite interprets hexadecimal literals as signed bit patterns.
	return int64(bits)
}
