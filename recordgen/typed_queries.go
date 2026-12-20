package recordgen

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"go/token"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/schema"
)

const stampPrefix = "// queries.sql sha256: "

func queryStamp(src []byte) string {
	if len(src) == 0 {
		return ""
	}
	return fmt.Sprintf("%s%x\n", stampPrefix, sha256.Sum256(src))
}

// QueriesCurrent checks only SQL edits. Use db:generate --check for schema drift.
func QueriesCurrent(generated, src []byte) bool {
	if len(src) == 0 {
		return !bytes.HasPrefix(generated, []byte(Header+stampPrefix))
	}
	return bytes.HasPrefix(generated, []byte(Header+queryStamp(src)))
}

// QueryFile contains annotated SQL and a prepare-only description callback.
type QueryFile struct {
	Describe func(string) (Description, error)
	Dir      string // Directory containing handwritten result structs.
	Text     string
}

// Description lists parameters in binding order and columns in scan order.
// PostgreSQL types use catalog names. SQLite uses declared types and named binds.
type Description struct {
	Params, Columns []SQLField
}

type SQLField struct{ Name, Type string }

type namedQuery struct {
	into            string
	name, mode, sql string
	params, columns []SQLField
	bindOrder       []int
	snapshot        bool
}

func (g *generator) declareQuery(name, origin string) error {
	if token.IsExported(name) {
		return g.declare(name, origin)
	}
	if !token.IsIdentifier(name) || strings.HasPrefix(name, "_") || name == "init" || token.Lookup(name).IsKeyword() {
		return fmt.Errorf("invalid query name %q", name)
	}
	if prev, ok := g.names[name]; ok {
		return fmt.Errorf("%s and %s both generate %s", prev, origin, name)
	}
	g.names[name] = origin
	return nil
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
	if err := g.declareQuery(q.name, "SQL query"); err != nil {
		return err
	}
	switch q.mode {
	case ":one", ":many", ":each", ":exec", ":execrows":
	default:
		return fmt.Errorf("unknown query mode %q", q.mode)
	}
	results, err := q.parse(lines)
	if err != nil {
		return err
	}
	if q.mode == ":each" {
		for _, param := range q.params {
			if param.Name == "visit" {
				return fmt.Errorf("reserved parameter name %q", param.Name)
			}
		}
	}
	return g.describeQuery(target, file, q, results)
}
func (g *generator) describeQuery(target Target, file QueryFile, q *namedQuery, results map[string]string) error {
	if file.Describe == nil {
		return fmt.Errorf("missing SQL description callback")
	}
	if target == PostgreSQL && len(q.params) > 0 && strings.Contains(q.sql, "@") {
		if err := q.rewritePostgres(); err != nil {
			return err
		}
	}
	desc, err := file.Describe(q.sql)
	if err != nil {
		return err
	}
	if len(q.bindOrder) > 0 {
		if len(q.bindOrder) != len(desc.Params) {
			return fmt.Errorf("named parameter count differs from statement description")
		}
		fields := make([]SQLField, len(desc.Params))
		for i, index := range q.bindOrder {
			fields[index] = desc.Params[i]
		}
		desc.Params = fields
	}
	if err := g.bindParams(target, q.params, desc.Params); err != nil {
		return err
	}
	return g.resolveColumns(target, file, q, desc.Columns, results)
}

var positionalBind = regexp.MustCompile(`\$[0-9]+`)

// pgx's lexer knows which @names are inside strings and comments. Rewrite
// once at generation time while keeping the declared Go argument order.
func (q *namedQuery) rewritePostgres() error {
	args := pgx.NamedArgs{}
	for i, p := range q.params {
		args[p.Name] = i
	}
	sql, order, err := args.RewriteQuery(context.Background(), nil, q.sql, nil)
	if err != nil || len(order) == 0 {
		return err
	}
	if positionalBind.MatchString(q.sql) {
		return fmt.Errorf("use either named or positional PostgreSQL parameters")
	}
	if len(order) != len(q.params) {
		return fmt.Errorf("named bindings do not match -- params")
	}
	for _, v := range order {
		index, ok := v.(int)
		if !ok {
			return fmt.Errorf("undeclared named PostgreSQL parameter")
		}
		q.bindOrder = append(q.bindOrder, index)
	}
	q.sql = sql
	return nil
}

func (q *namedQuery) parse(lines []string) (map[string]string, error) {
	results := map[string]string{}
	for len(lines) > 0 {
		line := strings.TrimSpace(lines[0])
		if value, ok := strings.CutPrefix(line, "-- into:"); ok {
			name := strings.TrimSpace(value)
			if q.into != "" || !token.IsIdentifier(name) || name == "_" {
				return nil, fmt.Errorf("invalid or duplicate -- into: %q", name)
			}
			q.into = name
			lines = lines[1:]
			continue
		}
		params := strings.HasPrefix(line, "-- params:")
		if line != "" && !params && !strings.HasPrefix(line, "-- result:") {
			break
		}
		lines = lines[1:]
		if line == "" {
			continue
		}
		_, fields, _ := strings.Cut(line, ":")
		if err := q.parseFields(fields, params, results); err != nil {
			return nil, err
		}
	}
	return results, q.statement(lines)
}
func (q *namedQuery) parseFields(fields string, params bool, results map[string]string) error {
	for part := range strings.SplitSeq(fields, ",") {
		words := strings.Fields(part)
		if len(words) < 1 || len(words) > 2 || !token.IsIdentifier(words[0]) || words[0] == "_" {
			return fmt.Errorf("invalid field %q", part)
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
				return fmt.Errorf("expected unique result name and type for %q", part)
			}
			results[name] = words[1]
		}
	}
	return nil
}
func (q *namedQuery) statement(lines []string) error {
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
		return fmt.Errorf("missing SQL or invalid statement")
	}
	return nil
}

func (g *generator) resolveColumns(target Target, file QueryFile, q *namedQuery, columns []SQLField, results map[string]string) error {
	q.columns = make([]SQLField, len(columns))
	if (q.mode == ":one" || q.mode == ":many" || q.mode == ":each") != (len(q.columns) > 0) {
		return fmt.Errorf("%s incompatible with %d result columns", q.mode, len(q.columns))
	}
	if q.into != "" {
		if len(columns) == 0 || len(results) > 0 {
			return fmt.Errorf("-- into: requires rows and replaces the -- result: directive")
		}
		return g.into(target, file, q, columns)
	}
	seen := map[string]bool{}
	for i, col := range columns {
		name := GoName(col.Name)
		if !token.IsIdentifier(name) || !token.IsExported(name) || seen[name] {
			return fmt.Errorf("invalid or duplicate field %q, give %q a unique SQL alias", name, col.Name)
		}
		seen[name] = true
		typ, err := g.queryType(target, col, results[col.Name], true, true)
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
		if err := validateParameter(p, seen); err != nil {
			return err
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
		typ, err := g.queryType(target, f, p.Type, false, true)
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

func (g *generator) queryType(target Target, f SQLField, decl string, result, importType bool) (string, error) {
	inferred := goTypes[f.Type]
	if target == PostgreSQL && strings.HasPrefix(f.Type, "_") {
		if elem := goTypes[f.Type[1:]]; elem != "" {
			inferred = "[]" + elem
		}
	}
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
	return g.validateQueryType(target, f, typ, decl, result, importType)
}
func (g *generator) validateQueryType(target Target, f SQLField, typ, decl string, result, importType bool) (string, error) {
	allowed := typ == "int"
	element := typ
	if strings.HasPrefix(typ, "[]") && typ != "[]byte" {
		if target == SQLite {
			switch typ {
			case "[]int64", "[]int32", "[]int", "[]string", "[]float64", "[]bool":
				if !result && typ == decl {
					return decl, nil
				}
			}
			return "", fmt.Errorf("%s: unsupported SQLite slice %q", f.Name, decl)
		}
		element = typ[2:]
	}
	for _, t := range goTypes {
		if t == element {
			allowed = true
			break
		}
	}
	if !allowed {
		return "", fmt.Errorf("%s: unsupported type %q", f.Name, decl)
	}
	if pkg, _, ok := strings.Cut(element, "."); ok && importType {
		g.imports[importPaths[pkg]] = true
	}
	return decl, nil
}

func validateParameter(p SQLField, seen map[string]bool) error {
	switch p.Name {
	case "string", "bool", "byte", "int", "int16", "int32", "int64", "uint32", "float32", "float64", "error", "nil", "any", "querySQL", "ctx", "db", "err", "rows", "row", "result", "sql", "sqlite", "pgx", "record", "context", "time", "pgtype", "jsontext", "net", "netip":
		return fmt.Errorf("reserved parameter name %q", p.Name)
	}
	first, _ := utf8.DecodeRuneInString(p.Name)
	if seen[p.Name] || !unicode.IsLower(first) {
		return fmt.Errorf("invalid or duplicate parameter %q", p.Name)
	}
	return nil
}
