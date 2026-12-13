package arel_test

import (
	"testing"

	"grail/arel"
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
}
