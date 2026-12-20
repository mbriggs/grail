package recordgen

import (
	"fmt"
	"go/token"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mbriggs/grail/schema"
)

// QueryFile contains annotated SQL and a prepare-only description callback.
type QueryFile struct {
	Text     string
	Describe func(string) (Description, error)
}

// Description lists parameters in binding order and columns in scan order.
// PostgreSQL types use catalog names. SQLite uses declared types and named binds.
type Description struct {
	Params, Columns []SQLField
}

type SQLField struct{ Name, Type string }

type namedQuery struct {
	name, mode, sql string
	params, columns []SQLField
}

func (g *generator) typedQueries(target Target, file QueryFile) error {
	lines := strings.Split(file.Text, "\n")
	for i := 0; i < len(lines); {
		line := strings.TrimSpace(lines[i])
		i++
		if line == "" || strings.HasPrefix(line, "--") && !strings.HasPrefix(line, "-- name:") {
			continue
		}
		header := strings.Fields(strings.TrimPrefix(line, "-- name:"))
		if !strings.HasPrefix(line, "-- name:") || len(header) != 2 {
			return fmt.Errorf("queries.sql:%d: expected -- name: Function :mode", i)
		}
		start := i
		for i < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[i]), "-- name:") {
			i++
		}
		q := namedQuery{name: header[0], mode: header[1]}
		if err := g.query(target, file, &q, lines[start:i]); err != nil {
			return fmt.Errorf("queries.sql:%d: %s: %w", start, q.name, err)
		}
	}
	return nil
}

func (g *generator) query(target Target, file QueryFile, q *namedQuery, lines []string) error {
	if err := g.declare(q.name, "SQL query"); err != nil {
		return err
	}
	switch q.mode {
	case ":one", ":many", ":exec", ":execrows":
	default:
		return fmt.Errorf("unknown query mode %q", q.mode)
	}
	results, err := q.parse(lines)
	if err != nil {
		return err
	}
	if file.Describe == nil {
		return fmt.Errorf("missing SQL description callback")
	}
	desc, err := file.Describe(q.sql)
	if err != nil {
		return err
	}
	if err := g.bindParams(target, q.params, desc.Params); err != nil {
		return err
	}
	return g.resolveColumns(target, q, desc.Columns, results)
}

func (q *namedQuery) parse(lines []string) (map[string]string, error) {
	results := map[string]string{}
	for len(lines) > 0 {
		line := strings.TrimSpace(lines[0])
		params := strings.HasPrefix(line, "-- params:")
		if line != "" && !params && !strings.HasPrefix(line, "-- result:") {
			break
		}
		lines = lines[1:]
		if line == "" {
			continue
		}
		_, fields, _ := strings.Cut(line, ":")
		for part := range strings.SplitSeq(fields, ",") {
			words := strings.Fields(part)
			if len(words) < 1 || len(words) > 2 || !token.IsIdentifier(words[0]) || words[0] == "_" {
				return nil, fmt.Errorf("invalid field %q", part)
			}
			name := words[0]
			if params {
				typ := ""
				if len(words) == 2 {
					typ = words[1]
				}
				q.params = append(q.params, SQLField{name, typ})
			} else {
				if len(words) != 2 || results[name] != "" {
					return nil, fmt.Errorf("expected unique result name and type for %q", part)
				}
				results[name] = words[1]
			}
		}
	}
	// Comments introducing the next header do not belong to this statement.
	for len(lines) > 0 {
		last := strings.TrimSpace(lines[len(lines)-1])
		if last != "" && !strings.HasPrefix(last, "--") {
			break
		}
		lines = lines[:len(lines)-1]
	}
	q.sql = strings.TrimSpace(strings.Join(lines, "\n"))
	if q.sql == "" || strings.ContainsRune(q.sql, 0) {
		return nil, fmt.Errorf("missing SQL or invalid statement")
	}
	return results, nil
}

func (g *generator) resolveColumns(target Target, q *namedQuery, columns []SQLField, results map[string]string) error {
	q.columns = make([]SQLField, len(columns))
	if (q.mode == ":one" || q.mode == ":many") != (len(q.columns) > 0) {
		return fmt.Errorf("%s incompatible with %d result columns", q.mode, len(q.columns))
	}
	seen := map[string]bool{}
	for i, col := range columns {
		name := GoName(col.Name)
		if !token.IsIdentifier(name) || !token.IsExported(name) || seen[name] {
			return fmt.Errorf("invalid or duplicate field %q, give %q a unique SQL alias", name, col.Name)
		}
		seen[name] = true
		typ, err := g.queryType(target, col, results[col.Name], true)
		if err != nil {
			return err
		}
		delete(results, col.Name)
		q.columns[i] = SQLField{name, typ}
	}
	for name := range results {
		return fmt.Errorf("unknown result column %q", name)
	}
	return g.emitQuery(target, q)
}

func (g *generator) bindParams(target Target, params, fields []SQLField) error {
	named := map[string]SQLField{}
	if target == SQLite {
		for _, f := range fields {
			if !strings.HasPrefix(f.Name, ":") {
				return fmt.Errorf("SQLite requires :name parameters, got %q", f.Name)
			}
			named[strings.TrimPrefix(f.Name, ":")] = f
		}
	}
	seen := map[string]bool{}
	for i, p := range params {
		switch p.Name {
		case "string", "bool", "byte", "int", "int16", "int32", "int64", "uint32", "float32", "float64", "error", "nil", "any", "querySQL", "ctx", "db", "err", "rows", "row", "result", "sql", "sqlite", "pgx", "record", "context", "time", "pgtype", "jsontext", "net", "netip":
			return fmt.Errorf("reserved parameter name %q", p.Name)
		}
		first, _ := utf8.DecodeRuneInString(p.Name)
		if seen[p.Name] || !unicode.IsLower(first) {
			return fmt.Errorf("invalid or duplicate parameter %q", p.Name)
		}
		seen[p.Name] = true
		var f SQLField
		if target == SQLite {
			var found bool
			f, found = named[p.Name]
			if !found {
				return fmt.Errorf("unused parameter %q", p.Name)
			}
			delete(named, p.Name)
		} else {
			if i >= len(fields) {
				return fmt.Errorf("unused parameter %q", p.Name)
			}
			f = fields[i]
		}
		typ, err := g.queryType(target, f, p.Type, false)
		if err != nil {
			return err
		}
		params[i].Type = typ
	}
	for name := range named {
		return fmt.Errorf("missing -- params: declaration for :%s", name)
	}
	if len(fields) > len(params) {
		return fmt.Errorf("missing -- params: declaration for %s", fields[len(params)].Name)
	}
	return nil
}

func (g *generator) queryType(target Target, f SQLField, decl string, result bool) (string, error) {
	inferred := goTypes[f.Type]
	if target == SQLite {
		inferred = sqliteType(schema.Column{Type: strings.ToUpper(f.Type)})
		if inferred == "any" {
			inferred = ""
		}
	}
	typ := strings.TrimPrefix(decl, "*")
	if typ == "" && decl == "" {
		if inferred == "" {
			return "", fmt.Errorf("%s needs an explicit Go type", f.Name)
		}
		typ = inferred
		decl = typ
		// Statement descriptions cannot distinguish nullable sides of outer joins.
		if result {
			decl = "*" + typ
		}
	}
	if inferred != "" && typ != inferred {
		return "", fmt.Errorf("%s: expected %s, got %s", f.Name, inferred, decl)
	}
	allowed := typ == "int"
	for _, t := range goTypes {
		if t == typ {
			allowed = true
			break
		}
	}
	if !allowed {
		return "", fmt.Errorf("%s: unsupported type %q", f.Name, decl)
	}
	if pkg, _, ok := strings.Cut(typ, "."); ok {
		g.imports[importPaths[pkg]] = true
	}
	return decl, nil
}
