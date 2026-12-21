package record

import (
	"strings"
	"testing"

	"github.com/mbriggs/grail/arel"
)

func TestThroughExclusion(t *testing.T) {
	type row struct{ ID int }
	src := arel.From[*row]("public", "items")
	a := NewAssociation[row]("items", Relation[row]{query: src, batches: &BatchSchema[row]{Keys: []BatchKey{{Primary: true, Columns: []string{"id"}}}}}, []string{"owner_id"}, nil, nil)
	path := NewThrough(a, Relation[row]{query: arel.From[*row]("public", "joins")}, "links", []string{"id"}, []string{"item_id"}, []string{"id"})
	excluded := path.ExcludingQuery(src.Where(arel.Column[*row, int]("id").Eq(7)))
	query, args, err := excluded.base.target.query.Build()
	if err != nil || !strings.Contains(query, "NOT") || len(args) != 1 || args[0] != 7 {
		t.Fatal(query, args, err)
	}
	original, args, err := path.base.target.query.Build()
	if err != nil || len(args) != 0 || strings.Contains(original, "WHERE") {
		t.Fatal(original, args, err)
	}
}
