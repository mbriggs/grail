package arel_test

import (
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
)

// Keep database latency out of measurements of the typed builder and renderer.
func BenchmarkQuery(b *testing.B) {
	posts := arel.From[post]("", "posts")
	id := arel.Column[post, int64]("id")
	room := arel.Column[post, int64]("room_id")
	body := arel.TextColumn[post]("body")
	query := func(cursor int64) arel.Select[post] {
		return posts.Project(id, body).Where(room.Eq(7), id.Expr().Lt(cursor), body.Like("grail%")).Order(id.Desc()).Limit(50)
	}
	b.Run("Compose", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = query(100)
		}
	})
	b.Run("ComposeAndBuild", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			sql, args, err := query(100).Build()
			if err != nil || len(sql) == 0 || len(args) != 4 {
				b.Fatal(sql, args, err)
			}
		}
	})
	b.Run("GroupedWrite", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			scope, err := sqlcore.GroupedWriteScope(sqlcore.WhereAssociationKey(posts, "", []string{"room_id"}, []arel.Argument{arel.Arg("pg_catalog", "int8", 7)}, []string{"room_id"}).
				Where(id.Eq(8)).GroupBy(id).Limit(1), []string{"id"}, nil)
			if err != nil {
				b.Fatal(err)
			}
			stmt, err := sqlcore.FilteredUpdate(scope, body.Set("edited"))
			if err != nil {
				b.Fatal(err)
			}
			if _, _, err := stmt.Build(); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkSum(b *testing.B) {
	posts := arel.From[post]("", "posts")
	score := arel.NumericColumn[post, int32, int64, float64]("score")
	b.ReportAllocs()
	for b.Loop() {
		sql, _, err := arel.Sum(posts, score).Build()
		if err != nil || sql == "" {
			b.Fatal(sql, err)
		}
	}
}
