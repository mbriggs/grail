package recordgen

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"go/token"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/queryfiles"
	"github.com/mbriggs/grail/schema"
)

const stampPrefix = "// queries.sql sha256: "
const structPrefix = "// query structs sha256: "

func (file QueryFile) stamp() string {
	digest := queryfiles.Digest(file.sources())
	if digest == "" {
		return ""
	}
	return stampPrefix + digest + "\n"
}

// queriesCurrent checks only SQL edits. Use db:generate --check for schema drift.
func (file QueryFile) queriesCurrent(generated []byte) bool {
	stamp := file.stamp()
	if stamp == "" {
		return !bytes.HasPrefix(generated, []byte(Header+stampPrefix))
	}
	return bytes.HasPrefix(generated, []byte(Header+stamp))
}

// Record only the fields used by SQL. A method edit or an unrelated form
// tag should not make the development server reconnect to the database.
func (g *generator) structStamp() string {
	var names []string
	var fields strings.Builder
	for _, name := range slices.Sorted(maps.Keys(g.models)) {
		if g.localTypes[name] == nil {
			continue
		}
		names = append(names, name)
		model := g.models[name]
		for _, key := range slices.Sorted(maps.Keys(model.fields)) {
			field := model.fields[key]
			fmt.Fprintf(&fields, "%s %s %q %q\n", name, field.Name, field.bind, field.Type)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return fmt.Sprintf("%s%x %s\n", structPrefix, sha256.Sum256([]byte(fields.String())), strings.Join(names, " "))
}

// Current checks SQL and its local Go structs without preparing any queries.
// Schema changes still require generation against the migrated database.
func (file QueryFile) Current(generated []byte) (bool, error) {
	if !file.queriesCurrent(generated) {
		return false, nil
	}
	lines := bytes.SplitN(generated, []byte("\n"), 4)
	if len(lines) < 3 || !bytes.HasPrefix(lines[2], []byte(structPrefix)) {
		return true, nil
	}
	line := string(lines[2])
	_, names, _ := strings.Cut(strings.TrimPrefix(line, structPrefix), " ")
	g := generator{models: make(map[string]queryModel)}
	for name := range strings.FieldsSeq(names) {
		if _, err := g.queryModel(file, name); err != nil {
			return false, err
		}
	}
	return line+"\n" == g.structStamp(), nil
}

// QueryFile contains a package's annotated SQL and a prepare-only description callback.
type QueryFile struct {
	Describe func(string) (Description, error)
	Dir      string // Directory containing handwritten parameter and result structs.
	Text     string // The SQL in queries.sql.
	Topics   []QueryTopic
}

// QueryTopic is one of the NAME.queries.sql files that a package can split its SQL into.
// They share the package's names.
type QueryTopic struct{ Name, Text string }

// ReadQueries reads queries.sql and every NAME.queries.sql in a package's directory.
func ReadQueries(dir string) (QueryFile, error) {
	files, err := queryfiles.Read(dir)
	file := QueryFile{Dir: dir}
	for _, f := range files {
		if f.Name == queryfiles.Default {
			file.Text = f.Text
		} else {
			file.Topics = append(file.Topics, QueryTopic(f))
		}
	}
	return file, err
}

func (file QueryFile) sources() []queryfiles.File {
	files := []queryfiles.File{{Name: queryfiles.Default, Text: file.Text}}
	for _, topic := range file.Topics {
		files = append(files, queryfiles.File(topic))
	}
	return files
}

// Empty reports whether there is no SQL.
func (file QueryFile) Empty() bool {
	return !slices.ContainsFunc(file.sources(), func(f queryfiles.File) bool { return strings.TrimSpace(f.Text) != "" })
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
	origin          string // Where it is, for a duplicate name.
	params, columns []SQLField
	bindings        []queryBinding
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
	for _, source := range file.sources() {
		if err := g.querySource(target, file, source); err != nil {
			return err
		}
	}
	return nil
}

func (g *generator) querySource(target Target, file QueryFile, source queryfiles.File) error {
	lines := strings.Split(source.Text, "\n")
	for i := 0; i < len(lines); {
		line := strings.TrimSpace(lines[i])
		i++
		if line == "" || strings.HasPrefix(line, "--") && !strings.HasPrefix(line, "-- name:") {
			continue
		}
		header := strings.Fields(strings.TrimPrefix(line, "-- name:"))
		if !strings.HasPrefix(line, "-- name:") || len(header) != 2 {
			return fmt.Errorf("%s:%d: expected -- name: Function :mode", source.Name, i)
		}
		start := i
		for i < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[i]), "-- name:") {
			i++
		}
		q := namedQuery{name: header[0], mode: header[1], origin: fmt.Sprintf("the query at %s:%d", source.Name, start)}
		if err := g.query(target, file, &q, lines[start:i]); err != nil {
			return fmt.Errorf("%s:%d: %s: %w", source.Name, start, q.name, err)
		}
	}
	return nil
}

func (g *generator) query(target Target, file QueryFile, q *namedQuery, lines []string) error {
	if err := g.declareQuery(q.name, q.origin); err != nil {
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
	if err := g.parameters(file, q); err != nil {
		return err
	}
	return g.describeQuery(target, file, q, results)
}
func (g *generator) describeQuery(target Target, file QueryFile, q *namedQuery, results map[string]string) error {
	if file.Describe == nil {
		return fmt.Errorf("missing SQL description callback")
	}
	if target == PostgreSQL && len(q.bindings) > 0 {
		if err := q.rewritePostgres(); err != nil {
			return err
		}
	}
	desc, err := file.Describe(q.sql)
	if err != nil {
		return err
	}
	if err := g.bindParams(target, q, desc.Params); err != nil {
		return err
	}
	if target == PostgreSQL && q.mode == ":exec" {
		desc.Columns = withoutVoid(desc.Columns)
	}
	return g.resolveColumns(target, file, q, desc.Columns, results)
}

var positionalBind = regexp.MustCompile(`\$[0-9]+`)

// Let pgx distinguish placeholders from dollar amounts in strings and comments.
// A fresh name increases the argument count only when the lexer consumes it.
func mixedBindings(sql string, args pgx.NamedArgs, count int) bool {
	if !positionalBind.MatchString(sql) {
		return false
	}
	const prefix = "_grail_position"
	suffix := 0
	for rest := sql; len(rest) >= len(prefix); {
		_, tail, ok := strings.Cut(rest, prefix)
		if !ok {
			break
		}
		suffix = max(suffix, 1+len(tail)-len(strings.TrimLeft(tail, "_")))
		rest = tail
	}
	name := prefix + strings.Repeat("_", suffix)
	probe := positionalBind.ReplaceAllString(sql, "@"+name)
	_, order, err := args.RewriteQuery(context.Background(), nil, probe, nil)
	return err != nil || len(order) > count
}

// pgx's lexer knows which @names are inside strings and comments. Rewrite
// once at generation time while keeping the declared Go argument order.
func (q *namedQuery) rewritePostgres() error {
	args := pgx.NamedArgs{}
	for _, b := range q.bindings {
		args[b.name] = b
	}
	sql, order, err := args.RewriteQuery(context.Background(), nil, q.sql, nil)
	if err != nil {
		return err
	}
	if len(order) == 0 {
		for _, b := range q.bindings {
			if b.field.Name != "" {
				return fmt.Errorf("struct parameter %s requires named bindings such as @%s", q.params[b.index].Name, b.name)
			}
		}
		return nil
	}
	if mixedBindings(q.sql, args, len(order)) {
		return fmt.Errorf("use either named or positional PostgreSQL parameters")
	}
	if len(order) != len(q.bindings) {
		return fmt.Errorf("named bindings do not match -- params")
	}
	for i, v := range order {
		b, ok := v.(queryBinding)
		if !ok {
			return fmt.Errorf("undeclared named PostgreSQL parameter")
		}
		q.bindings[i] = b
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
		if line != "" && !headerLine(line) {
			if !strings.HasPrefix(line, "--") || !slices.ContainsFunc(leadingComments(lines), headerLine) {
				break // The statement, or a comment that belongs to it.
			}
			line = ""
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
	if i := slices.IndexFunc(lines, headerLine); i >= 0 {
		return nil, fmt.Errorf("%q has to come before the SQL", strings.TrimSpace(lines[i]))
	}
	return results, q.statement(lines)
}

// headerLine recognizes a declaration that belongs between -- name: and the SQL.
func headerLine(line string) bool {
	line = strings.TrimSpace(line)
	return slices.ContainsFunc([]string{"-- params:", "-- result:", "-- into:"}, func(prefix string) bool { return strings.HasPrefix(line, prefix) })
}

// leadingComments are the lines before the SQL.
func leadingComments(lines []string) []string {
	end := slices.IndexFunc(lines, func(line string) bool {
		line = strings.TrimSpace(line)
		return line != "" && !strings.HasPrefix(line, "--")
	})
	if end < 0 {
		return lines
	}
	return lines[:end]
}
func (q *namedQuery) parseFields(fields string, params bool, results map[string]string) error {
	if params && strings.TrimSpace(fields) == "" {
		return nil
	}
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

// withoutVoid drops columns that hold no value, such as pg_advisory_xact_lock's. If any
// column does hold one, it keeps them all, so that the error counts what the query returns.
func withoutVoid(columns []SQLField) []SQLField {
	if slices.ContainsFunc(columns, func(col SQLField) bool { return col.Type != "void" }) {
		return columns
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

func (g *generator) bindParams(target Target, q *namedQuery, fields []SQLField) error {
	named := map[string]SQLField{}
	if target == SQLite {
		for _, f := range fields {
			if !strings.HasPrefix(f.Name, ":") {
				return fmt.Errorf("SQLite requires :name parameters, got %q", f.Name)
			}
			named[strings.TrimPrefix(f.Name, ":")] = f
		}
	}
	for i, b := range q.bindings {
		var f SQLField
		if target == SQLite {
			var found bool
			f, found = named[b.name]
			if !found {
				return fmt.Errorf("unused parameter %q", b.name)
			}
			delete(named, b.name)
		} else {
			if i >= len(fields) {
				return fmt.Errorf("unused parameter %q", b.name)
			}
			f = fields[i]
		}
		scalar := b.field.Name == ""
		typ, err := g.queryType(target, f, b.argument(q).Type, false, scalar)
		if err != nil {
			return fmt.Errorf("%s: %w", b.argument(q).Name, err)
		}
		if scalar {
			q.params[b.index].Type = typ
		}
	}
	for name := range named {
		return fmt.Errorf("missing -- params: declaration for :%s", name)
	}
	if len(fields) > len(q.bindings) {
		return fmt.Errorf("missing -- params: declaration for %s", fields[len(q.bindings)].Name)
	}
	return nil
}

func (g *generator) queryType(target Target, f SQLField, decl string, result, importType bool) (string, error) {
	inferred := ""
	if target == PostgreSQL {
		var err error
		inferred, err = g.postgresQueryType(f)
		if err != nil {
			return "", err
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
		if result && !strings.HasPrefix(typ, "pgtype.Multirange[") {
			decl = "*" + typ
		}
	}
	if inferred != "" && typ != inferred && !uuidText(inferred, typ) {
		return "", fmt.Errorf("%s: expected %s, got %s", f.Name, inferred, decl)
	}
	return g.validateQueryType(target, f, typ, decl, result, importType)
}

// uuidText accepts strings for UUIDs, which pgx sends as text and reads in their usual form.
// PostgreSQL refuses one that isn't a UUID, as it does in a cast.
func uuidText(inferred, declared string) bool {
	return inferred == "pgtype.UUID" && declared == "string" || inferred == "[]pgtype.UUID" && declared == "[]string"
}

func (g *generator) validateQueryType(target Target, f SQLField, typ, decl string, result, importType bool) (string, error) {
	if strings.HasPrefix(decl, "*pgtype.Multirange[") {
		return "", fmt.Errorf("%s: use %s without a pointer, nil represents NULL", f.Name, typ)
	}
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
	if target == SQLite && !queryScalar(element) {
		return "", fmt.Errorf("%s: unsupported type %q", f.Name, decl)
	}
	if pkg, _, ok := strings.Cut(element, "."); ok && importType {
		g.imports[importPaths[pkg]] = true
	}
	return decl, nil
}

func validateParameter(p SQLField, seen map[string]bool) error {
	switch p.Name {
	case "string", "bool", "byte", "int", "int16", "int32", "int64", "uint32", "float32", "float64", "error", "nil", "any", "querySQL", "arel", "ctx", "db", "err", "rows", "row", "result", "sql", "sqlite", "pgx", "record", "context", "time", "pgtype", "jsontext", "net", "netip":
		return fmt.Errorf("reserved parameter name %q", p.Name)
	}
	first, _ := utf8.DecodeRuneInString(p.Name)
	if seen[p.Name] || !unicode.IsLower(first) {
		return fmt.Errorf("invalid or duplicate parameter %q", p.Name)
	}
	return nil
}

func (g *generator) postgresQueryType(f SQLField) (string, error) {
	name, array := strings.CutPrefix(f.Type, "_")
	inferred := goTypes[name]
	if g.enums[name] {
		_, typ, _ := strings.Cut(name, ".")
		inferred = GoName(typ)
	} else if rangeTypes[rangeName(name)].wrapper != "" {
		inferred = scalar(schema.Column{TypeSchema: "pg_catalog", Type: name})
	}
	if inferred == "" {
		return "", fmt.Errorf("%s: unsupported PostgreSQL type %q", f.Name, f.Type)
	}
	if array {
		inferred = "[]" + inferred
	}
	return inferred, nil
}
