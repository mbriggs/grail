package arel_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/mbriggs/grail/arel"
)

func TestFrameBounds(t *testing.T) {
	base := arel.PartitionBy[item](group)
	ordered := base.Order(score.Desc())
	current := arel.CurrentRow()
	first, last := arel.UnboundedPreceding(), arel.UnboundedFollowing()
	before, after := arel.Preceding(1), arel.Following(1)
	var missing arel.FrameBound
	for name, w := range map[string]arel.Window[item]{
		"missing_start":    ordered.RowsBetween(missing, last),
		"missing_end":      ordered.RowsBetween(first, missing),
		"after_partition":  ordered.RowsBetween(last, last),
		"before_partition": ordered.RowsBetween(first, first),
		"before_current":   ordered.RangeBetween(current, before),
		"after_current":    ordered.GroupsBetween(after, current),
		"crossing":         ordered.RowsBetween(after, before),
		"negative_start":   ordered.RowsBetween(arel.Preceding(-1), current),
		"negative_end":     ordered.RangeBetween(current, arel.Following(-1)),
		"missing_order":    base.RangeBetween(before, current),
		"extra_order":      ordered.RangeBetween(current, after).Order(id.Asc()),
		"unordered_groups": base.GroupsBetween(first, current),
	} {
		t.Run(name, func(t *testing.T) {
			for _, d := range []arel.Dialect{arel.PostgreSQL, arel.SQLite} {
				q := arel.From[item]("", "items").Project(arel.Bind[item](1), score.Sum().Over(w))
				sql, args, err := q.BuildFor(d)
				if err == nil || sql != "" || args != nil {
					t.Fatal(sql, args, err)
				}
			}
		})
	}
}

func TestFrameParameters(t *testing.T) {
	q := arel.From[item]("", "items")
	base := arel.PartitionBy[item](group).Order(score.Asc())
	w := base.Running().RowsBetween(arel.Preceding(0), arel.Following(3))
	stmt := q.Project(score.Sum().Over(w), score.Sum().Over(base.Entire()), score.Sum().Over(base)).Where(id.Eq(7))
	for _, tc := range []struct {
		frame   string
		dialect arel.Dialect
	}{
		{dialect: arel.PostgreSQL, frame: "ROWS BETWEEN $1 PRECEDING AND $2 FOLLOWING"},
		{dialect: arel.SQLite, frame: "ROWS BETWEEN ?1 PRECEDING AND ?2 FOLLOWING"},
	} {
		sql, args, err := stmt.BuildFor(tc.dialect)
		if err != nil || !reflect.DeepEqual(args, []any{0, 3, int32(7)}) || !strings.Contains(sql, tc.frame) || !strings.Contains(sql, "ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING") || strings.Count(sql, " BETWEEN ") != 2 {
			t.Fatal(sql, args, err)
		}
	}
}

func TestOffsetArguments(t *testing.T) {
	q := arel.From[item]("", "items")
	w := arel.Window[item]{}.Order(id.Asc())
	var missing arel.Value[item, int32]
	for _, expr := range []arel.Expr[item, int32]{
		arel.Lag(id, -1), arel.Lead(id, 0, 1, 2), arel.Lag(missing, 1),
	} {
		for _, d := range []arel.Dialect{arel.PostgreSQL, arel.SQLite} {
			sql, args, err := q.Project(expr.Over(w)).BuildFor(d)
			if err == nil || sql != "" || args != nil {
				t.Fatal(sql, args, err)
			}
		}
	}
}
