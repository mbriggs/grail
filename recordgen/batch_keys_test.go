package recordgen

import (
	"strings"
	"testing"

	"github.com/mbriggs/grail/schema"
)

func TestBatchKeysSeparateIdentityFromCursorProof(t *testing.T) {
	var g generator
	g.batchKeys(schema.Table{PrimaryKey: []string{"id"}, Indexes: []schema.Index{
		{Valid: true, Unique: true, Deferrable: true, Columns: []string{"pending"}},
		{Valid: true, Unique: true, Primary: true, NonstandardOrder: true, Columns: []string{"id"}},
		{Valid: true, Unique: true, Columns: []string{"stable"}},
	}})
	got := g.body.String()
	if strings.Contains(got, "pending") || !strings.Contains(got, `"id"},Primary:true,IdentityOnly:true`) || !strings.Contains(got, `"stable"`) {
		t.Fatal(got)
	}
}
