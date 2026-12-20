package main

import (
	"fmt"
	"strings"

	"github.com/mbriggs/grail/recordgen"
	"github.com/mbriggs/grail/schema"
)

// queryCore isolates the cost of the typed read surface, without persistence,
// scanning or eager loading. All tables share one Arel implementation.
// Keep this probe private until those missing layers have been measured.
func queryCore(tables []schema.Table) []byte {
	var b strings.Builder
	b.WriteString(`package main

import (
 "github.com/mbriggs/grail/arel"
 "time"
)

type source struct{}
type predicate[T any] struct{ value arel.Predicate[source] }
type order[T any] struct{ value arel.Order[source] }
type column[T,V any] string
func(c column[T,V]) Eq(v V)predicate[T]{return predicate[T]{arel.Column[source,V](c).Eq(v)}}
func(c column[T,V]) Asc()order[T]{return order[T]{arel.Column[source,V](c).Asc()}}
type relation[T any] struct{ q arel.Select[source] }
func(r relation[T]) Where(p predicate[T])relation[T]{r.q=r.q.Where(p.value);return r}
func(r relation[T]) Order(o order[T])relation[T]{r.q=r.q.Order(o.value);return r}
func(r relation[T]) Limit(n int)relation[T]{r.q=r.q.Limit(n);return r}
func(r relation[T]) SQL()(string,[]any,error){return r.q.BuildFor(arel.PostgreSQL)}
func project(table string,names ...string)arel.Select[source]{
 cols:=make([]arel.Term[source],len(names))
 for i,name:=range names{cols[i]=arel.ColumnTerm[source](name)}
 return arel.From[source]("public",table).ProjectRecord(cols)
}
`)
	types := map[string]string{"int8": "int64", "text": "string", "timestamptz": "time.Time"}
	for _, t := range tables {
		name := recordgen.RelationName(t.Name)
		row := strings.TrimSuffix(name, "s")
		fmt.Fprintf(&b, "type %s struct {\n", row)
		for _, c := range t.Columns {
			fmt.Fprintf(&b, "%s %s\n", recordgen.GoName(c.Name), types[c.Type])
		}
		fmt.Fprintf(&b, "}\nvar %s = struct {\nrelation[*%s]\n", name, row)
		for _, c := range t.Columns {
			fmt.Fprintf(&b, "%s column[*%s,%s]\n", recordgen.GoName(c.Name), row, types[c.Type])
		}
		fmt.Fprintf(&b, "}{relation:relation[*%s]{project(%q", row, t.Name)
		for _, c := range t.Columns {
			fmt.Fprintf(&b, ",%q", c.Name)
		}
		b.WriteString(")},\n")
		for _, c := range t.Columns {
			fmt.Fprintf(&b, "%s:%q,\n", recordgen.GoName(c.Name), c.Name)
		}
		b.WriteString("}\n")
	}
	return []byte(b.String())
}
