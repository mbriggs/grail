package recordgen

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jinzhu/inflection"
	"grail/schema"
)

type tableID struct{ schema, name string }

func id(t schema.Table) tableID      { return tableID{t.Schema, t.Name} }
func singular(t schema.Table) string { return GoName(inflection.Singular(t.Name)) }

type association struct {
	name          string
	target        schema.Table
	local, remote []string
	many          bool
	forward       bool
	via           *through
	inverse       int
}

type through struct {
	middle schema.Table
	source association
	write  bool
}

func uniqueKey(t schema.Table, cols []string) bool {
	matches := func(keys []string) bool {
		if len(keys) == 0 || len(keys) > len(cols) {
			return false
		}
		for _, name := range keys {
			if name == "" || !slices.Contains(cols, name) {
				return false
			}
		}
		return true
	}
	if matches(t.PrimaryKey) {
		return true
	}
	for _, idx := range t.Indexes {
		columns := idx.Columns
		if columns == nil {
			columns = idx.Keys
		}
		if idx.Unique && idx.Valid && !idx.Partial && idx.Predicate == "" && matches(columns) {
			return true
		}
	}
	return false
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
			many := !uniqueKey(child, fk.Columns)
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
			out[id(child)] = append(out[id(child)], association{name: role, target: parent, local: fk.Columns, remote: fk.ReferencedColumns, forward: true})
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
		if !ok || first.forward {
			return fmt.Errorf("through %v: expected a reverse association on %s", key, owner.Name)
		}
		second, ok := direct(first.target, p.Source)
		if !ok || (!first.many && !second.many) || (second.forward && id(second.target) == id(owner) && slices.Equal(first.remote, second.local) && slices.Equal(first.local, second.remote)) {
			return fmt.Errorf("through %v: invalid collection path via %s", key, first.target.Name)
		}
		name := second.name
		if !second.many {
			name = inflection.Plural(name)
			if second.name == singular(second.target) {
				name = GoName(second.target.Name)
			}
		}
		a := association{name: name + "Through" + first.name, target: second.target, local: first.local, remote: first.remote, many: true, via: &through{first.target, second, p.Writable}}
		if p.Writable && !a.canWrite() {
			return fmt.Errorf("through %v: writes require independent writable foreign keys whose union is a primary or unconditional unique key on %s", key, first.target.Name)
		}
		g.associations[id(owner)] = append(g.associations[id(owner)], a)
	}
	return nil
}

func (a association) model() string { return singular(a.target) }

func (a association) canWrite() bool {
	if a.via == nil || !a.via.source.forward {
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
	cols := slices.Concat(a.remote, a.via.source.local)
	exact := func(keys []string) bool {
		if len(keys) != len(cols) {
			return false
		}
		for _, name := range cols {
			if !slices.Contains(keys, name) {
				return false
			}
		}
		return true
	}
	if exact(a.via.middle.PrimaryKey) {
		return true
	}
	for _, idx := range a.via.middle.Indexes {
		if idx.Valid && idx.Unique && !idx.Partial && idx.Predicate == "" && exact(idx.Columns) {
			return true
		}
	}
	return false
}

func (a association) fieldType(model, runtime string) string {
	if a.via == nil {
		return fmt.Sprintf("%s.Association[%s,%s]", runtime, model, a.model())
	}
	kind := "Through"
	if a.via.write {
		kind = "Links"
	}
	return fmt.Sprintf("%s.%s[%s,%s,%s]", runtime, kind, model, singular(a.via.middle), a.model())
}

func keyArg(c schema.Column, value string) string {
	ns, typ := c.DeclaredTypeSchema, c.DeclaredType
	if typ == "" {
		ns, typ = c.TypeSchema, c.Type
	}
	return fmt.Sprintf("arel.Arg(%q,%q,%s)", ns, typ, value)
}

func keyReader(owner schema.Table, cols []string) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "func(row *%s) []arel.Argument{\n", singular(owner))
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
			field = "*" + field
		}
		args = append(args, keyArg(c, field))
	}
	fmt.Fprintf(&b, "return []arel.Argument{%s}}", strings.Join(args, ","))
	return b.String(), nil
}

func (g *generator) associationLiteral(owner schema.Table, model string, a association) (string, error) {
	runtime := g.backend.runtime()
	key, err := keyReader(owner, a.local)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s.NewAssociation(%q,%s,%#v,%s,func(row *%s,items []%s){", runtime, model+"."+a.name, g.backend.source(a.target), a.remote, key, model, a.model())
	if a.many {
		fmt.Fprintf(&b, "if items==nil{items=[]%s{}};row.%s=items", a.model(), a.name)
	} else {
		fmt.Fprintf(&b, "row.%s=nil;if len(items)>0{row.%s=&items[0]}", a.name, a.name)
	}
	b.WriteString("})")
	if runtime == "sqlite" && !a.forward {
		fmt.Fprintf(&b, ".WithParent(%q,%#v)", owner.Name, a.local)
	} else if !a.forward && a.via == nil {
		fmt.Fprintf(&b, ".WithParentKeys(%#v)", a.local)
	}
	if a.inverse > 0 {
		inverse := g.associations[id(a.target)][a.inverse-1]
		fmt.Fprintf(&b, ".WithInverse(%q,func(child *%s,owner *%s){child.%s=owner})", a.model()+"."+inverse.name, a.model(), model, inverse.name)
	}
	if a.via == nil {
		return b.String(), nil
	}
	m, s := a.via.middle, a.via.source
	alias := "_grail_link"
	for a.target.Name == alias || owner.Name == alias {
		alias += "_"
	}
	path := fmt.Sprintf("%s.NewThrough(%s,%s,%q,%#v,%#v,%#v)", runtime, b.String(), g.backend.source(m), alias, a.local, s.local, s.remote)
	if runtime == "sqlite" {
		path += fmt.Sprintf(".WithSource(%q,%t)", a.target.Name, !s.forward)
	}
	if !a.via.write {
		return path, nil
	}
	targetKey, err := keyReader(a.target, s.remote)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s.NewLinks(%s,store%s,%s)", runtime, path, singular(m), targetKey), nil
}
