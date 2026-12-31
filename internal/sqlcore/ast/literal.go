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
	if text, ok := numberText(v); ok {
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

func numberText(v reflect.Value) (string, bool) {
	if v.CanInt() {
		return strconv.FormatInt(v.Int(), 10), true
	}
	if v.CanUint() {
		return strconv.FormatUint(v.Uint(), 10), true
	}
	if v.CanFloat() && !math.IsNaN(v.Float()) && !math.IsInf(v.Float(), 0) {
		return strconv.FormatFloat(v.Float(), 'f', -1, v.Type().Bits()), true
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
