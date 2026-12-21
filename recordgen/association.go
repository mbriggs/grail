package recordgen

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jinzhu/inflection"
	"github.com/mbriggs/grail/schema"
)

type tableID struct{ schema, name string }

func id(t schema.Table) tableID      { return tableID{t.Schema, t.Name} }
func singular(t schema.Table) string { return GoName(inflection.Singular(t.Name)) }

type association struct {
	via           *through
	name          string
	target        schema.Table
	local, remote []string
	inverse       int
	many          bool
	forward       bool
}

type through struct {
	middle schema.Table
	source association
	write  bool
}

// Resolve both directions together. A role like editor_id gets its own
// reverse name when two foreign keys reference the same table.
func associations(tables []schema.Table) map[tableID][]association {
	byID := map[tableID]schema.Table{}
	for _, t := range tables {
		byID[id(t)] = t
	}
	out := map[tableID][]association{}
	for _, child := range tables {
		for fkIndex, fk := range child.ForeignKeys {
			parent, ok := byID[tableID{fk.ReferencedSchema, fk.ReferencedTable}]
			if !ok {
				continue
			}
			role := singular(parent)
			if len(fk.Columns) == 1 && strings.HasSuffix(fk.Columns[0], "_id") {
				if candidate := GoName(strings.TrimSuffix(fk.Columns[0], "_id")); candidate != "" {
					role = candidate
				}
			}
			ref := association{name: role, target: parent, local: fk.Columns, remote: fk.ReferencedColumns, forward: true}
			many := !associationKey(child, ref)
			reverse := singular(child)
			if many {
				reverse = GoName(child.Name)
			}
			if role != singular(parent) {
				for otherIndex, other := range child.ForeignKeys {
					if otherIndex != fkIndex && other.ReferencedTable == parent.Name && other.ReferencedSchema == parent.Schema {
						reverse += "By" + role
						break
					}
				}
			}
			childIndex := len(out[id(child)])
			out[id(child)] = append(out[id(child)], ref)
			out[id(parent)] = append(out[id(parent)], association{name: reverse, inverse: childIndex + 1, target: child, local: fk.ReferencedColumns, remote: fk.Columns, many: many})
			if !many {
				out[id(child)][childIndex].inverse = len(out[id(parent)])
			}
		}
	}
	return out
}

// Through selects two direct associations. Owner is the database table name.
// Via and Source are the generated Go association names on the owner and middle.
// Two singular edges produce a read-only pointer. Any plural edge yields a slice.
type Through struct {
	Owner    string `json:"owner"`
	Via      string `json:"via"`
	Source   string `json:"source"`
	Writable bool   `json:"writable,omitempty"`
}

func (g *generator) addThrough(tables []schema.Table, paths []Through) error {
	seen := map[[3]string]bool{}
	direct := func(t schema.Table, name string) (association, bool) {
		for _, a := range g.associations[id(t)] {
			if a.via == nil && a.name == name {
				return a, true
			}
		}
		return association{}, false
	}
	for _, p := range paths {
		key := [3]string{p.Owner, p.Via, p.Source}
		if seen[key] {
			return fmt.Errorf("duplicate through path %v", key)
		}
		seen[key] = true
		i := slices.IndexFunc(tables, func(t schema.Table) bool { return t.Name == p.Owner })
		if i < 0 {
			return fmt.Errorf("through %v: unknown owner table", key)
		}
		owner := tables[i]
		first, ok := direct(owner, p.Via)
		if !ok {
			return fmt.Errorf("through %v: unknown association %s on %s", key, p.Via, owner.Name)
		}
		second, ok := direct(first.target, p.Source)
		if !ok {
			return fmt.Errorf("through %v: unknown association %s on %s", key, p.Source, first.target.Name)
		}
		if reverses(owner, first, second) {
			return fmt.Errorf("through %v: %s reverses %s", key, p.Source, p.Via)
		}
		many := first.many || second.many
		if !many && p.Writable {
			return fmt.Errorf("through %v: singular paths are read-only", key)
		}
		name := second.name
		if first.many && !second.many {
			name = inflection.Plural(name)
			if second.name == singular(second.target) {
				name = GoName(second.target.Name)
			}
		}
		a := association{name: name + "Through" + first.name, target: second.target, local: first.local, remote: first.remote, many: many, forward: first.forward, via: &through{middle: first.target, source: second, write: p.Writable}}
		if p.Writable && !a.canWrite(owner) {
			return fmt.Errorf("through %v: writes require independent writable foreign keys whose union is a primary or unconditional unique key with matching equality on %s", key, first.target.Name)
		}
		g.associations[id(owner)] = append(g.associations[id(owner)], a)
	}
	return nil
}

func (a association) model() string { return singular(a.target) }

func (a association) canWrite(owner schema.Table) bool {
	if a.forward || a.via == nil || !a.via.source.forward {
		return false
	}
	for _, col := range a.via.source.local {
		if slices.Contains(a.remote, col) {
			return false
		}
	}
	for _, c := range a.via.middle.Columns {
		if (slices.Contains(a.remote, c.Name) || slices.Contains(a.via.source.local, c.Name)) && (c.Generated != "" || c.Identity == "always") {
			return false
		}
	}
	return associationKey(a.via.middle, association{target: owner, local: a.remote, remote: a.local}, a.via.source)
}

func (a association) fieldType(model, runtime string) string {
	if a.ownsChildren() {
		return fmt.Sprintf("childAssociation[%s,%s]", model, a.model())
	}
	if a.via == nil {
		return fmt.Sprintf("%s.Association[%s,%s]", runtime, model, a.model())
	}
	kind := "Through"
	if a.via.write {
		kind = "Links"
	}
	return fmt.Sprintf("%s.%s[%s,%s,%s]", runtime, kind, model, singular(a.via.middle), a.model())
}

// Match SQLite's bound key representation in pending touches too. Dates
// retain the local day. UTC strips monotonic readings without rounding.
func keyValue(c schema.Column, value string) string {
	if c.TypeSchema != "" {
		return value
	}
	if c.Type == "DATE" {
		return "(" + value + ").Format(time.DateOnly)"
	}
	if sqliteType(c) == "time.Time" {
		return "(" + value + ").UTC()"
	}
	return value
}

// Normalize before both binding and hashing. Two representations of one
// PostgreSQL key must also identify one pending touch across savepoints.
func temporalKey(c schema.Column) string {
	if c.TypeSchema != "pg_catalog" {
		return ""
	}
	switch c.Type {
	case "date":
		return "time.Date(t.Year(),t.Month(),t.Day(),0,0,0,0,time.UTC)"
	case "timestamp":
		return "time.Date(t.Year(),t.Month(),t.Day(),t.Hour(),t.Minute(),t.Second(),t.Nanosecond(),time.UTC).Truncate(time.Microsecond)"
	case "timestamptz":
		return "t.UTC().Truncate(time.Microsecond)"
	}
	return ""
}

func (g *generator) canonicalKey(c schema.Column, value string) string {
	expr := temporalKey(c)
	if expr == "" {
		return keyValue(c, value)
	}
	name := c.Type + "Key"
	g.helpers[name] = fmt.Sprintf("func %s(t time.Time) time.Time {return %s}\n", name, expr)
	if c.Array {
		g.imports["slices"] = true
		array := c.Type + "ArrayKey"
		g.helpers[array] = fmt.Sprintf("func %s(src []time.Time) []time.Time {dst:=slices.Clone(src);for i,t:=range src {dst[i]=%s(t)};return dst}\n", array, name)
		name = array
	}
	return name + "(" + value + ")"
}

// Key conversion copies temporal arrays. Batch boundaries use the raw
// snapshot because only the database compares those values.
func (g *generator) snapshotArgument(c schema.Column, field string) string {
	if temporalKey(c) != "" {
		return ""
	}
	return g.snapshotKey(c, field)
}

func (g *generator) keyArg(c schema.Column, value string) string {
	ns, typ := c.DeclaredTypeSchema, c.DeclaredType
	if typ == "" {
		ns, typ = c.TypeSchema, c.Type
	}
	return fmt.Sprintf("arel.Arg(%q,%q,%s)", ns, typ, g.canonicalKey(c, value))
}

func (g *generator) keyReader(owner schema.Table, cols []string, element string, encode func(schema.Column, string) string) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "func(row *%s) []%s{\n", singular(owner), element)
	var args []string
	for _, name := range cols {
		i := slices.IndexFunc(owner.Columns, func(c schema.Column) bool { return c.Name == name })
		if i < 0 {
			return "", fmt.Errorf("unknown association key %s.%s", owner.Name, name)
		}
		c := owner.Columns[i]
		field := "row." + GoName(name)
		if c.Nullable {
			fmt.Fprintf(&b, "if %s==nil{return nil}\n", field)
			if g.pointerField(c) {
				field = "*" + field
			}
		}
		local := "key" + GoName(name)
		if snapshot := g.snapshotArgument(c, local); snapshot != "" {
			fmt.Fprintf(&b, "%s:=%s\n%s", local, field, snapshot)
			field = local
		}
		args = append(args, encode(c, field))
	}
	fmt.Fprintf(&b, "return []%s{%s}}", element, strings.Join(args, ","))
	return b.String(), nil
}

func (g *generator) associationSource(t schema.Table) string {
	return fmt.Sprintf("%s.RelationOf(store%s.Collection)", g.backend.runtime(), singular(t))
}

func (g *generator) associationStore(model string) string {
	name := "associationStore" + model
	g.helpers[name] = fmt.Sprintf("\nvar %s=%s.AssociationStore(store%s)\n", name, g.backend.runtime(), model)
	return name
}

func (g *generator) associationLiteral(owner schema.Table, model string, a association) (string, error) {
	runtime := g.backend.runtime()
	key, err := g.keyReader(owner, a.local, "arel.Argument", g.keyArg)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s.NewAssociation(%q,%s,%#v,%s,func(row *%s,items []%s){", runtime, model+"."+a.name, g.associationSource(a.target), a.remote, key, model, a.model())
	if a.many {
		fmt.Fprintf(&b, "if items==nil{items=[]%s{}};row.%s=items", a.model(), a.name)
	} else {
		fmt.Fprintf(&b, "row.%s=nil;if len(items)>0{row.%s=&items[0]}", a.name, a.name)
	}
	b.WriteString("})")
	if a.forward {
		fmt.Fprintf(&b, ".WithForeignKeys(%#v)", a.local)
	} else if runtime == "sqlite" {
		fmt.Fprintf(&b, ".WithParent(%q,%#v)", owner.Name, a.local)
	} else if a.via == nil {
		fmt.Fprintf(&b, ".WithParentKeys(%#v)", a.local)
	}
	if a.inverse > 0 {
		inverse := g.associations[id(a.target)][a.inverse-1]
		fmt.Fprintf(&b, ".WithInverse(%q,func(child *%s,owner *%s){child.%s=owner})", a.model()+"."+inverse.name, a.model(), model, inverse.name)
	}
	if a.ownsChildren() {
		g.childTypes()
		return fmt.Sprintf("%s{%s,%s,childPlanner[%[4]s](ops%[4]s{}).writePlan}", a.fieldType(model, runtime), b.String(), g.associationStore(a.model()), a.model()), nil
	}
	if a.via == nil {
		return b.String(), nil
	}
	m, s := a.via.middle, a.via.source
	alias := linkAlias(a.target.Name, owner.Name)
	path := fmt.Sprintf("%s.NewThrough(%s,%s,%q,%#v,%#v,%#v)", runtime, b.String(), g.associationSource(m), alias, a.local, s.local, s.remote)
	if runtime == "sqlite" {
		path += fmt.Sprintf(".WithSource(%q,%t)", a.target.Name, !s.forward)
	}
	if !a.via.write {
		return path, nil
	}
	targetKey, err := g.keyReader(a.target, s.remote, "arel.Argument", g.keyArg)
	if err != nil {
		return "", err
	}
	store := "*" + g.associationStore(singular(m))
	return fmt.Sprintf("%s.NewLinks(%s,%s,%s)", runtime, path, store, targetKey), nil
}

// Only generated reverse edges to keyed tables can assign a child owner.
// The embedded association and relation retain all existing read operations.
func (a association) ownsChildren() bool {
	if a.forward || a.via != nil || !tracks(a.target) {
		return false
	}
	for _, c := range a.target.Columns {
		if slices.Contains(a.remote, c.Name) && (c.Generated != "" || c.Identity == "always") {
			return false
		}
	}
	return true
}

// Use an interface method value to avoid cyclic initialization on self joins.
// Bind it once per edge so read-only For calls allocate no write closures.
func (g *generator) childTypes() {
	g.helpers["childAssociation"] = fmt.Sprintf(`
type childPlanner[T any] interface{ writePlan(T,bool)([]any,record.Row[T],error) }
type childAssociation[P,T any] struct {
 %[1]s.Association[P,T]
 store *record.StoreFor[T,%[1]s.DB]
 plan func(T,bool)([]any,record.Row[T],error)
}
type childRows[T any] struct {
 %[1]s.Relation[T]
 record.ChildWrites[T,%[1]s.DB]
}
func (a childAssociation[P,T]) For(owner *P) childRows[T]{
 q:=a.Association.For(owner)
 return childRows[T]{q,a.store.ForOwner(q.Query(),a.plan)}
}
`, g.backend.runtime())
}

func reverses(owner schema.Table, first, second association) bool {
	return !first.forward && second.forward && id(second.target) == id(owner) && slices.Equal(first.remote, second.local) && slices.Equal(first.local, second.remote)
}

func linkAlias(target, owner string) string {
	alias := "_grail_link"
	// Each suffix eliminates one of the two possible conflicts.
	const aliasConflicts = 2
	for range aliasConflicts {
		if target != alias && owner != alias {
			break
		}
		alias += "_"
	}
	return alias
}
