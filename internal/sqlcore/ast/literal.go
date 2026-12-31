package ast

import (
	"database/sql/driver"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"
)

// literal writes a value into the SQL. Strings have no type of their own, so the column
// decides how PostgreSQL reads them, as in the definition of the index.
func (c *Compiler) literal(value any) {
	if c.err != nil {
		return
	}
	text, err := literalText(value, c.dialect)
	if err != nil {
		c.err = err
		return
	}
	c.writeString(text)
}

func literalText(value any, dialect Dialect) (string, error) {
	value, err := storedValue(value, dialect)
	if err != nil {
		return "", err
	}
	if value == nil {
		return "NULL", nil
	}
	if at, ok := value.(time.Time); ok {
		// A bound time gives a DATE column its own day, and any other column its instant.
		if dialect == PostgreSQL && at.Format(time.DateOnly) != at.UTC().Format(time.DateOnly) {
			return "", fmt.Errorf("arel: %v is on another day in UTC, so give a partial index predicate the UTC time", at)
		}
		return quoteLiteral(at.UTC().Format("2006-01-02 15:04:05.999999999Z07:00"), dialect)
	}
	v := reflect.ValueOf(value)
	if v.Kind() == reflect.String {
		return quoteLiteral(v.String(), dialect)
	}
	if v.Kind() == reflect.Bool {
		if dialect == PostgreSQL {
			return strings.ToUpper(strconv.FormatBool(v.Bool())), nil
		}
		return map[bool]string{true: "1", false: "0"}[v.Bool()], nil
	}
	if text, ok := numberText(v, dialect); ok {
		return text, nil
	}
	return "", fmt.Errorf("arel: cannot write %T in a partial index predicate, use UniqueIndex to name the index", value)
}

// storedValue follows pointers and asks a driver.Valuer, as a driver does for an argument.
func storedValue(value any, dialect Dialect) (any, error) {
	if dialect == SQLite {
		value = SQLiteArgument(value)
	}
	v := reflect.ValueOf(value)
	if v.Kind() == reflect.Pointer && v.IsNil() {
		return nil, nil //nolint:nilnil // SQL has a NULL.
	}
	if valuer, ok := value.(driver.Valuer); ok {
		stored, err := valuer.Value()
		if dialect == SQLite {
			stored = SQLiteArgument(stored)
		}
		return stored, err
	}
	if v.Kind() == reflect.Pointer {
		return v.Elem().Interface(), nil
	}
	return value, nil
}

func numberText(v reflect.Value, dialect Dialect) (string, bool) {
	if v.CanInt() {
		text := strconv.FormatInt(v.Int(), 10)
		if v.Int() < 0 {
			text = "(" + text + ")" // A cast binds tighter than the sign, and the lowest integer has no positive one.
		}
		return text, true
	}
	if v.CanUint() && (dialect == PostgreSQL || v.Uint() <= math.MaxInt64) {
		return strconv.FormatUint(v.Uint(), 10), true
	}
	if v.CanFloat() && !math.IsNaN(v.Float()) && !math.IsInf(v.Float(), 0) {
		bits := v.Type().Bits()
		if dialect == SQLite {
			bits = 64 // It has no smaller float, so a driver widens the value.
		}
		return strconv.FormatFloat(v.Float(), 'f', -1, bits), true
	}
	return "", false
}

func quoteLiteral(s string, dialect Dialect) (string, error) {
	if strings.IndexByte(s, 0) >= 0 {
		return "", fmt.Errorf("arel: NUL in a partial index predicate")
	}
	quoted := "'" + strings.ReplaceAll(s, "'", "''") + "'"
	if dialect == PostgreSQL && strings.Contains(s, `\`) {
		// An escape string reads the same whatever standard_conforming_strings is.
		quoted = "E" + strings.ReplaceAll(quoted, `\`, `\\`)
	}
	return quoted, nil
}
