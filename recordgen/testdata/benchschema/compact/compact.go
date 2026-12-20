// Package compact measures a limited pointer-shaped API against a real
// PostgreSQL connection. It only targets the benchmark's temporary tables.
package compact

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/arel"
)

type DB interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

type source struct{}
type Predicate[P any] struct{ value arel.Predicate[source] }
type Order[P any] struct{ value arel.Order[source] }
type Assignment[P any] struct{ value arel.Assignment[source] }
type Column[P, V any] string

func (c Column[P, V]) Eq(v V) Predicate[P]   { return Predicate[P]{arel.Column[source, V](c).Eq(v)} }
func (c Column[P, V]) Asc() Order[P]         { return Order[P]{arel.Column[source, V](c).Asc()} }
func (c Column[P, V]) Set(v V) Assignment[P] { return Assignment[P]{arel.Column[source, V](c).Set(v)} }

type Relation[P any] struct {
	q    arel.Select[source]
	scan func(pgx.Row) (P, error)
}

func (r Relation[P]) Where(p Predicate[P]) Relation[P] { r.q = r.q.Where(p.value); return r }
func (r Relation[P]) Order(o Order[P]) Relation[P]     { r.q = r.q.Order(o.value); return r }
func (r Relation[P]) Limit(n int) Relation[P]          { r.q = r.q.Limit(n); return r }
func (r Relation[P]) SQL() (string, []any, error)      { return r.q.Build() }
func (r Relation[P]) All(ctx context.Context, db DB) ([]P, error) {
	sql, args, err := r.SQL()
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []P{}
	for rows.Next() {
		row, err := r.scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

type Table[P any] struct {
	Relation[P]
	table  string
	fields []arel.Term[source]
}

func From[P any](name string, scan func(pgx.Row) (P, error), names ...string) Table[P] {
	fields := make([]arel.Term[source], len(names))
	for i, n := range names {
		fields[i] = arel.ColumnTerm[source](n)
	}
	q := arel.From[source]("pg_temp", name).ProjectRecord(fields)
	return Table[P]{Relation: Relation[P]{q, scan}, table: name, fields: fields}
}
func byID(id int64) arel.Predicate[source] { return arel.Column[source, int64]("id").Eq(id) }
func (t Table[P]) Find(ctx context.Context, db DB, id int64) (P, error) {
	sql, args, err := t.q.Where(byID(id)).Build()
	if err != nil {
		var zero P
		return zero, err
	}
	return t.scan(db.QueryRow(ctx, sql, args...))
}
func (t Table[P]) Create(ctx context.Context, db DB, attrs ...Assignment[P]) (P, error) {
	return t.write(ctx, db, arel.Insert[source]("pg_temp", t.table).Values(fields(attrs)...))
}
func (t Table[P]) Update(ctx context.Context, db DB, id int64, attrs ...Assignment[P]) (P, error) {
	return t.write(ctx, db, arel.Update[source]("pg_temp", t.table).Set(fields(attrs)...).Where(byID(id)))
}
func (t Table[P]) Destroy(ctx context.Context, db DB, id int64) (P, error) {
	return t.write(ctx, db, arel.Delete[source]("pg_temp", t.table).Where(byID(id)))
}
func fields[P any](values []Assignment[P]) []arel.Assignment[source] {
	out := make([]arel.Assignment[source], len(values))
	for i, v := range values {
		out[i] = v.value
	}
	return out
}
func (t Table[P]) write(ctx context.Context, db DB, m arel.Mutation[source]) (P, error) {
	sql, args, err := m.Returning(t.fields...).Build()
	if err != nil {
		var zero P
		return zero, err
	}
	return t.scan(db.QueryRow(ctx, sql, args...))
}
