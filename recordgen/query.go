package recordgen

import (
	"fmt"
	"go/token"
	"slices"
	"strings"

	"github.com/jinzhu/inflection"
	"github.com/mbriggs/grail/schema"
)

// The catalog keeps native SQL declarations. Each backend owns their Go
// representation, aggregate results and write conventions.
type backend interface {
	column(schema.Column) columnType
	target() Target
}

type columnType struct {
	scalar                             string
	sum, average, textColumn           string
	ordered, timestamp, date, zoneless bool
	cursor, identity                   bool
}

type postgresBackend struct{}

func (postgresBackend) column(c schema.Column) columnType {
	typ := columnType{scalar: scalar(c), ordered: ordered(c), date: c.TypeSchema == "pg_catalog" && c.Type == "date"}
	// XML and ltree scan into strings but have no native LIKE operator.
	if typ.scalar == "string" && typ.ordered && c.Type != "ltree" {
		typ.textColumn = "Text"
	}
	typ.identity = true // Native keys can support equality without cursor ordering.
	typ.cursor = typ.ordered || c.Type == "bool" || c.Type == "bytea" || c.Type == "oid"
	if c.TypeSchema == "pg_catalog" && !c.Array {
		typ.zoneless = c.Type == "timestamp"
		typ.timestamp = typ.zoneless || c.Type == "timestamptz"
		a := sums[c.Type]
		typ.sum, typ.average = a[0], a[1]
	}
	return typ
}

func writableTable(t schema.Table) bool {
	return t.Kind == "" || t.Kind == "table"
}

func (postgresBackend) target() Target { return PostgreSQL }

// A scalar pgx multirange already represents NULL with a nil slice.
// Scanning through an extra pointer can panic during pgx scan planning.
func (g *generator) pointerField(c schema.Column) bool {
	return c.Nullable && (c.Array || !strings.HasPrefix(g.backend.column(c).scalar, "pgtype.Multirange["))
}

func (g *generator) valueType(c schema.Column) (string, error) {
	field := g.backend.column(c).scalar
	if field == "" {
		return "", fmt.Errorf("unsupported PostgreSQL type %s on %s", c.SQLType, c.Name)
	}
	if pkg, _, ok := strings.Cut(field, "."); ok {
		g.imports[importPaths[pkg]] = true
	}
	if c.Array {
		field = "[]" + field
	}
	return field, nil
}

func ordered(c schema.Column) bool {
	if c.Array {
		return false
	}
	if c.EnumValues != nil {
		return true
	}
	switch c.Type {
	case "bit", "varbit", "int2", "int4", "int8", "float4", "float8", "numeric", "date", "time", "timestamp", "timestamptz", "interval", "varchar", "bpchar", "text", "citext", "ltree", "uuid", "inet", "cidr", "macaddr", "macaddr8":
		return true
	}
	return false
}

// PostgreSQL widens integer and real aggregates independently of the input.
var sums = map[string][2]string{
	"int2": {"int64", "pgtype.Numeric"}, "int4": {"int64", "pgtype.Numeric"},
	"int8": {"pgtype.Numeric", "pgtype.Numeric"}, "numeric": {"pgtype.Numeric", "pgtype.Numeric"},
	"float4": {"float32", "float64"}, "float8": {"float64", "float64"},
}

func reserved(field string) bool {
	switch field {
	case "Table", "TouchFields", "Collection", "WithSnapshot", "Key", "Diff", "Changes", "Original", "New", "IsNew", "IsPersisted", "Save", "Create", "Find", "Update", "Destroy", "DestroyWhere",
		"Touch", "TouchWhere", "UpdateCounters", "UpdateCountersWhere",
		"BuildInsert", "BuildUpsert", "InsertAll", "UpsertAll", "FindOrCreate", "CreateOrFind":
		return true
	case "GroupBy", "Having", "Sole", "Take", "FirstN", "LastN", "Last", "Nth", "ReadPage", "CreateWith", "InBatches", "FindInBatches", "FindEach", "WithBatchSchema", "FindMany", "Excluding", "ExcludingQuery", "InOrderOf", "None", "Contains", "Empty", "One", "Many", "Exists", "Reorder", "UpdateAll", "DeleteAll", "ForKeyShare", "ForNoKeyUpdate", "Preload", "Distinct", "DistinctOn", "ForUpdate", "ForShare", "LockOf", "NoWait", "SkipLocked", "Relation", "Query", "Scope", "Join", "As", "Order", "Where", "Limit", "Offset", "First", "All", "Count", "SQL":
		return true
	}
	return false
}

// queries emits a collection and typed fields for both writable tables and views.
func (g *generator) queries(t schema.Table, model string, overloads map[string]int) error {
	name := RelationName(t.Name)
	if err := g.declare(name, t.Schema+"."+t.Name); err != nil {
		return err
	}
	var fields, values strings.Builder
	if tracks(t) {
		fmt.Fprintf(&g.body, "type ops%s struct{record.Table[%s]}\n", model, model)
		fmt.Fprintf(&fields, "ops%s\n", model)
		fmt.Fprintf(&values, "ops%s:ops%s{Table:store%s},\n", model, model, model)
	} else {
		fmt.Fprintf(&fields, "record.Collection[%s]\n", model)
		fmt.Fprintf(&values, "Collection:store%s.Collection,\n", model)
		if writableTable(t) {
			g.keylessWrites()
			fmt.Fprintf(&g.body, "type ops%s struct{keylessWrites[%s]}\n", model, model)
			fmt.Fprintf(&fields, "ops%s\n", model)
			fmt.Fprintf(&values, "ops%s:ops%s{keylessWrites:store%s},\n", model, model, model)
		}
	}
	used := map[string]bool{}
	tag := "*" + model
	for _, c := range t.Columns {
		field := QueryField(c.Name)
		if used[field] {
			return fmt.Errorf("%s: duplicate query field %s", name, field)
		}
		used[field] = true
		typ, err := g.valueType(c)
		if err != nil {
			return err
		}
		column, literal := g.queryColumn(c, tag, typ)
		if plain := GoName(c.Name); field != plain {
			fmt.Fprintf(&fields, "%s%s.%s queries the column %s, because the name %s is taken.\n", renamed, name, field, c.Name, plain)
		}
		fmt.Fprintf(&fields, "%s %s\n", field, column)
		fmt.Fprintf(&values, "%s: %s,\n", field, literal)
	}
	for _, a := range g.associations[id(t)] {
		if used[a.name] {
			return fmt.Errorf("%s: duplicate association field %s", name, a.name)
		}
		used[a.name] = true
		literal, err := g.associationLiteral(t, model, a)
		if err != nil {
			return err
		}
		fmt.Fprintf(&fields, "%s %s\n", a.name, a.fieldType(model))
		fmt.Fprintf(&values, "%s:%s,\n", a.name, literal)
	}
	if err := g.collection(t, model, name, fields.String(), values.String()); err != nil {
		return err
	}
	for _, f := range t.Functions {
		if err := g.function(t, model, f, overloads[f.Name] > 1); err != nil {
			return err
		}
	}
	return nil
}

func (g *generator) function(t schema.Table, model string, f schema.Function, overloaded bool) error {
	name := GoName(f.Name)
	var params, args []string
	if overloaded {
		name += "By"
	}
	for i, c := range f.Arguments {
		typ, err := g.valueType(c)
		if err != nil {
			return fmt.Errorf("function %s: %w", f.Name, err)
		}
		if overloaded {
			if i > 0 {
				name += "And"
			}
			if c.Array {
				name += "Array"
			}
			name += GoName(c.DeclaredType)
		}
		param := fmt.Sprintf("arg%d", i+1)
		if c.Name != "" && token.IsIdentifier(c.Name) {
			param += GoName(c.Name)
		}
		params = append(params, param+" "+typ)
		args = append(args, fmt.Sprintf("arel.Arg(%q,%q,%s)", c.DeclaredTypeSchema, c.DeclaredType, param))
	}
	if overloaded && len(params) == 0 {
		name += "Default"
	}
	if err := g.declare(name, "function "+f.Name); err != nil {
		return err
	}
	fmt.Fprintf(&g.body, "func %s(%s) record.Relation[%s] {\nreturn record.Function(store%s,%q,%q,%s)\n}\n\n", name, strings.Join(params, ", "), model, model, t.Schema, f.Name, strings.Join(args, ", "))
	return nil
}

type writePolicy struct {
	columns                                                            map[string]schema.Column
	versionType                                                        string
	writable, stamps, updateOnly, touchable, dates, zoneless, counters []string
}

// CheckLockVersion reports a lock_version column that will not protect
// generated writes. Tables without the convention and read-only views
// need no diagnostic. Use the engine from the inspected catalog.
func CheckLockVersion(t schema.Table) error {
	if !writableTable(t) {
		return nil
	}
	for _, c := range t.Columns {
		if c.Name == "lock_version" {
			if reason := lockVersionProblem(t, c); reason != "" {
				return fmt.Errorf("%s.lock_version: optimistic locking disabled (%s)", t.Name, reason)
			}
			break
		}
	}
	return nil
}

func lockVersionProblem(t schema.Table, c schema.Column) string {
	switch {
	case len(t.PrimaryKey) == 0:
		return "table needs a primary key"
	case slices.Contains(t.PrimaryKey, c.Name):
		return "column is part of the primary key"
	case c.Generated != "" || c.Identity != "":
		return "column is generated by the database"
	case c.Nullable:
		return "column must be NOT NULL"
	}
	if t.Engine == schema.SQLite {
		if sqliteType(c) != "int64" {
			return "expected integer affinity"
		}
	} else if c.Array || c.TypeSchema != "pg_catalog" || (c.Type != "int4" && c.Type != "int8") {
		return "expected integer or bigint"
	}
	return ""
}

func (g *generator) writePolicy(t schema.Table) writePolicy {
	var policy writePolicy
	foreign := map[string]bool{}
	for _, fk := range t.ForeignKeys {
		for _, name := range fk.Columns {
			foreign[name] = true
		}
	}

	policy.columns = map[string]schema.Column{}
	for _, c := range t.Columns {
		policy.columns[c.Name] = c
		if c.Generated != "" || c.Identity == "always" {
			continue
		}
		native := g.backend.column(c)
		if c.Name == "lock_version" && lockVersionProblem(t, c) == "" {
			policy.versionType = native.scalar
			continue
		}
		policy.writable = append(policy.writable, c.Name)
		if native.sum != "" && !c.Array && !foreign[c.Name] && !slices.Contains(t.PrimaryKey, c.Name) {
			policy.counters = append(policy.counters, c.Name)
		}
		policy.addTimestamp(t, c, native)

	}
	return policy
}

// Only substitute binary equality where PostgreSQL lacks native equality.
// In particular, jsonb must keep its structural comparison.
func binaryEquality(t schema.Table) map[string]string {
	send := map[string]string{}
	for _, c := range t.Columns {
		if c.TypeSchema != "pg_catalog" {
			continue
		}
		switch c.Type {
		// Geometry equality can ignore position, precision or scale.
		// Compare the values PostgreSQL would actually store.
		case "json", "xml", "point", "box", "circle", "line", "lseg", "path":
			send[c.Name] = c.Type + "_send"
		case "polygon":
			send[c.Name] = "poly_send"
		default:
			continue
		}
		if c.Array {
			send[c.Name] = "array_send"
		}
	}
	return send
}

// Keyless tables expose collection and bulk methods without promoting the
// low-level key-taking forms of Find, Update, Destroy or Touch.
func (g *generator) keylessWrites() {
	g.helpers["keylessWrites"] = `
type keylessWrites[T any] interface{
 Create(context.Context, record.DB, ...record.Assignment[T]) (T,error)
 BuildInsert([]record.Row[T],record.InsertOptions[T])(arel.Mutation[*T],error)
 BuildUpsert([]record.Row[T],record.UpsertOptions[T])(arel.Mutation[*T],error)
 InsertAll(context.Context,record.DB,[]record.Row[T],record.InsertOptions[T])([]T,error)
 UpsertAll(context.Context,record.DB,[]record.Row[T],record.UpsertOptions[T])([]T,error)
 FindOrCreate(context.Context,record.DB,record.Lookup[T])(T,bool,error)
 CreateOrFind(context.Context,record.DB,record.Lookup[T])(T,bool,error)
 UpdateCountersWhere(context.Context,record.DB,arel.Scope[*T],...record.CounterUpdate[T])([]T,error)
 TouchWhere(context.Context,record.DB,arel.Scope[*T],...record.TouchOptions[T])([]T,error)
}
`
}

func (g *generator) keyedWrites(t schema.Table, model string, policy writePolicy) error {
	store := "store" + model

	var params, keys, keyArgs []string
	var snapshot strings.Builder
	for _, key := range t.PrimaryKey {
		c := policy.columns[key]
		typ, err := g.valueType(c)
		if err != nil {
			return err
		}
		arg := "key" + GoName(key)
		snapshot.WriteString(g.snapshotArgument(c, arg))
		params = append(params, arg+" "+typ)
		keys = append(keys, g.canonicalKey(c, arg))
		keyArgs = append(keyArgs, g.keyArg(c, arg))
	}
	fmt.Fprintf(&g.body, "func (ops%s) Key(%s) record.Key[%s]{%sreturn record.NewKey[%s](%s)}\n\n", model, strings.Join(params, ","), model, snapshot.String(), model, strings.Join(keyArgs, ","))
	if len(policy.counters) > 0 {
		fmt.Fprintf(&g.body, "func (ops%s) UpdateCounters(ctx context.Context,db record.DB,%s,updates ...record.CounterUpdate[%s])(%s,error){return %s.UpdateCounters(ctx,db,[]any{%s},updates...)}\n\n", model, strings.Join(params, ", "), model, model, store, strings.Join(keys, ", "))
	}
	g.rowWrites(model, params, keys, policy, snapshot.String())
	g.save(t, model, policy)
	return nil
}

func (g *generator) rowWrites(model string, params, keys []string, policy writePolicy, snapshot string) {
	store := "store" + model

	versionType, touchable := policy.versionType, policy.touchable
	for _, op := range []string{"Find", "Update", "Destroy", "DestroyWhere", "Touch"} {
		if op == "Touch" && len(touchable) == 0 {
			continue
		}

		fn := op
		signature := "ctx context.Context, db record.DB"
		call := "ctx,db"

		if op == "DestroyWhere" {
			signature += ", scope arel.Scope[*" + model + "]"
			call += ",scope"
		}
		signature += ", " + strings.Join(params, ", ")
		ids := strings.Join(keys, ", ")
		if versionType != "" && op != "Find" {
			signature += ", expectedVersion " + versionType
			ids += ", expectedVersion"
		}
		if op == "Update" || op == "Touch" {
			ids = "[]any{" + ids + "}"
		}
		call += ", " + ids
		if op == "Touch" {
			signature += ", opts ...record.TouchOptions[" + model + "]"
			call += ", opts..."
			op = "TouchFields"
		}
		if op == "Update" {
			signature += ", fields ...record.Assignment[" + model + "]"
			call += ", fields..."
		}
		// Inlining a forwarding call exposes the concrete store to every
		// importer. Keep the SQL engine in the records package, including
		// when callers need just Find. See docs/research/query-builds.md.
		fmt.Fprintln(&g.body, "//go:noinline")
		fmt.Fprintf(&g.body, "func (ops%s) %s(%s)(%s,error){\nreturn %s.%s(%s)\n}\n\n", model, fn, signature, model, store, op, call)
	}
}

const renamed = "// Renamed: "

// Renames lists the columns whose query field couldn't have the expected name, for
// those that an earlier version of the generated file didn't mention.
func Renames(before, after []byte) []string {
	var added []string
	for line := range strings.Lines(string(after)) {
		note, ok := strings.CutPrefix(strings.TrimSpace(line), renamed)
		if ok && !strings.Contains(string(before), renamed+note) {
			added = append(added, note)
		}
	}
	return added
}

// QueryField names a column on the generated table, avoiding relation methods.
func QueryField(column string) string {
	field := GoName(column)
	if reserved(field) {
		return field + "Column"
	}
	return field
}

// RelationName disambiguates table and type names for uncountable nouns.
func RelationName(table string) string {
	name := GoName(table)
	if name == GoName(inflection.Singular(table)) {
		return name + "Table"
	}
	return name
}

// Select equality from the stored scalar, including the element of an
// array. Aggregate return types do not participate in change tracking.
func (g *generator) comparisonOption(c schema.Column) string {
	if !strings.HasPrefix(g.backend.column(c).scalar, "pgtype.") {
		return ""
	}
	g.imports["github.com/mbriggs/grail/record/pg"] = true
	return ",pg.Equal"
}

// Diff and Save must agree on what a column stores. DATE and timestamp
// columns share a Go type, including inside PostgreSQL arrays, but a date is a day
// in its own location.
func (g *generator) comparisonField(relation string, c schema.Column) string {
	field := relation + "." + QueryField(c.Name)
	// Rich columns are structs. Pass their addresses to avoid boxing a copy.
	// Other generated fields are already interfaces.
	if c.Array || richColumn(c) {
		field = "&" + field
	}
	if g.backend.column(c).date {
		return "record.DateField(" + field + ")"
	}
	return field
}

// Compare the two database snapshots without following association pointers.
func (g *generator) diff(t schema.Table, model, relation string) {
	fmt.Fprintf(&g.body, "func (ops%s) Diff(before,after *%s) record.Diff[%s] {\nvar d record.Diff[%s]\n", model, model, model, model)
	for _, c := range t.Columns {
		op := "Compare"
		if g.pointerField(c) {
			op = "CompareNullable"
		}
		field := GoName(c.Name)
		fmt.Fprintf(&g.body, "record.%s(&d,%s,before.%s,after.%s%s)\n", op, g.comparisonField(relation, c), field, field, g.comparisonOption(c))
	}
	fmt.Fprintln(&g.body, "return d\n}")
}

func (g *generator) queryColumn(c schema.Column, tag, typ string) (string, string) {
	g.imports["github.com/mbriggs/grail/arel"] = true
	return g.collectionColumn(c, tag, typ)
}
func (g *generator) catalogColumn(c schema.Column, tag, typ, subtype string) (column, literal string) {
	switch {
	case c.Type == "interval":
		column = fmt.Sprintf("arel.Interval[%s,%s]", tag, typ)
		literal = fmt.Sprintf("%s{Ordered:arel.Ordered[%s,%s]{Column:%q}}", column, tag, typ, c.Name)
	case subtype != "":
		bound := goTypes[subtype]
		if pkg, _, ok := strings.Cut(bound, "."); ok {
			g.imports[importPaths[pkg]] = true
		}
		column = fmt.Sprintf("arel.Range[%s,%s,%s]", tag, typ, bound)
		literal = fmt.Sprintf("%s{Column:%q,Subtype:%q}", column, c.Name, subtype)
	case c.Type == "jsonb":
		column = fmt.Sprintf("arel.JSONB[%s,%s]", tag, typ)
		literal = fmt.Sprintf("%s{Column:%q}", column, c.Name)
	case c.Type == "tsvector":
		column = fmt.Sprintf("arel.TSVector[%s,%s]", tag, typ)
		literal = fmt.Sprintf("%s{Column:%q}", column, c.Name)
	}
	return column, literal
}

func (policy *writePolicy) addTimestamp(t schema.Table, c schema.Column, native columnType) {
	if c.Array || (!native.timestamp && !native.date) || native.scalar != "time.Time" {
		return
	}
	if native.date {
		policy.dates = append(policy.dates, c.Name)
	}
	if native.zoneless {
		policy.zoneless = append(policy.zoneless, c.Name)
	}
	if !slices.Contains(t.PrimaryKey, c.Name) {
		policy.touchable = append(policy.touchable, c.Name)
	}
	switch c.Name {
	case "created_at", "created_on", "updated_at", "updated_on":
		if !hasValueDefault(c) {
			policy.stamps = append(policy.stamps, c.Name)
		} else if c.Name == "updated_at" || c.Name == "updated_on" {
			policy.updateOnly = append(policy.updateOnly, c.Name)
		}
	}
}
