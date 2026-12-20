package assoc

import (
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record/internal/batch"
	"strings"
	"testing"
)

func TestThroughExclusion(t *testing.T) {
	type row struct{ ID int }
	src := arel.From[*row]("public", "items")
	a := NewAssociation[row]("items", Target[row, int, int]{Query: src, Schema: &batch.Schema[row]{Keys: []batch.Key{{Primary: true, Columns: []string{"id"}}}}}, []string{"owner_id"}, nil, nil)
	path := NewThrough(a, arel.From[*row]("public", "joins"), "links", []string{"id"}, []string{"item_id"}, []string{"id"})
	excluded := path.ExcludingQuery(src.Where(arel.Column[*row, int]("id").Eq(7)))
	query, args, err := excluded.base.target.Query.Build()
	if err != nil || !strings.Contains(query, "NOT") || len(args) != 1 || args[0] != 7 {
		t.Fatal(query, args, err)
	}
	original, args, err := path.base.target.Query.Build()
	if err != nil || len(args) != 0 || strings.Contains(original, "WHERE") {
		t.Fatal(original, args, err)
	}
}
