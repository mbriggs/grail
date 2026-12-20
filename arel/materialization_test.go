package arel_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/mbriggs/grail/arel"
)

func TestMaterializationSQL(t *testing.T) {
	q := arel.From[item]("", "items")
	base := arel.Named(`a"b`, q.Where(id.Eq(1)))
	second := arel.Named("other", q.Where(id.Eq(2)))
	for _, d := range []arel.Dialect{arel.PostgreSQL, arel.SQLite} {
		for _, tc := range []struct {
			hint string
			src  arel.CTE
		}{
			{src: base.Materialized(), hint: "MATERIALIZED "},
			{src: base.Materialized().NotMaterialized(), hint: "NOT MATERIALIZED "},
			{src: base, hint: ""},
		} {
			stmt, args, err := q.With(tc.src, second).Where(id.Eq(3)).BuildFor(d)
			if err != nil || !strings.HasPrefix(stmt, `WITH "a""b" AS `+tc.hint+"(") ||
				!strings.Contains(stmt, `, "other" AS (`) || !reflect.DeepEqual(args, []any{int32(1), int32(2), int32(3)}) {
				t.Fatal(stmt, args, err)
			}
		}
		src := base.NotMaterialized()
		m := arel.Update[item]("", "items").Set(id.Set(4)).Where(id.Eq(3))
		if stmt, _, err := m.With(src).BuildFor(d); err != nil || !strings.HasPrefix(stmt, `WITH "a""b" AS NOT MATERIALIZED (`) {
			t.Fatal(stmt, err)
		}
		if stmt, args, err := m.From(src).BuildFor(d); err == nil || stmt != "" || args != nil {
			t.Fatal(stmt, args, err)
		}
	}
}
