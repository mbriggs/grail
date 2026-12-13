package record_test

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"

	"grail/arel"
	"grail/record"
)

func TestLookupScopeValidation(t *testing.T) {
	s := record.NewStore[book]("", "books", nil, []string{"title", "id"}, nil)
	q := s.Table()
	title := arel.TextColumn[book]("title")
	id := arel.Column[book, int]("id")
	byID := q.Where(id.Eq(1))
	for _, match := range []arel.Source[book]{
		nil, q, q.CreateWith(title.Set("title")), byID.Limit(1), byID.Offset(2), byID.ForUpdate(), byID.Distinct(), byID.Where(id.Eq(2)),
		q.Where(id.Eq(1).And(title.Like("x%"))), q.Where(title.Like("x%").And(id.Eq(1))), q.Where(id.Eq(1).Or(id.Eq(2))),
		q.Where(title.Eq("x").Not()), q.Where(title.Lower().Eq("x")), q.Where(id.Eq(1).And(id.Eq(2))),
		byID.Join(arel.Cross[book](q)), arel.From[book]("", "other").Where(id.Eq(1)),
	} {
		lookup := record.Lookup[book]{Match: match}
		if _, ok, err := s.FindOrCreate(t.Context(), nil, lookup); ok || err == nil {
			t.Fatal("invalid lookup accepted")
		}
		if _, ok, err := s.CreateOrFind(t.Context(), nil, lookup); ok || err == nil {
			t.Fatal("invalid lookup accepted")
		}
	}
	if _, _, err := s.FindOrCreate(t.Context(), nil, record.Lookup[book]{Match: byID, UniqueIndex: "missing"}); err == nil {
		t.Fatal("unknown index")
	}
}

func TestLookupStatements(t *testing.T) {
	type row struct{ ID int }
	failure := errors.New("read or write failed")
	for _, test := range []struct {
		name      string
		readFirst bool
		results   []error
		want      []string
		created   bool
		err       error
	}{
		{"read hit", true, []error{nil}, []string{"SELECT"}, false, nil},
		{"read failure", true, []error{failure}, []string{"SELECT"}, false, failure},
		{"insert hit", false, []error{nil}, []string{"INSERT"}, true, nil},
		{"write failure", false, []error{failure}, []string{"INSERT"}, false, failure},
		{"competing insert", true, []error{sql.ErrNoRows, sql.ErrNoRows, nil}, []string{"SELECT", "INSERT", "SELECT"}, false, nil},
		{"deleted winner", false, []error{sql.ErrNoRows, sql.ErrNoRows}, []string{"INSERT", "SELECT"}, false, sql.ErrNoRows},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls []string
			scan := func(_ context.Context, _ int, stmt arel.Statement) (row, error) {
				text, args, err := stmt.Build()
				if err != nil {
					t.Fatal(err)
				}
				op := strings.Fields(text)[0]
				calls = append(calls, op)
				if len(calls) > len(test.results) {
					t.Fatal(calls)
				}
				if op == "SELECT" && (len(args) != 2 || args[0] != "key" || args[1] != 1) {
					t.Fatal(text, args)
				}
				if op == "INSERT" && (!strings.HasSuffix(text, " ON CONFLICT DO NOTHING") || len(args) != 2 || args[1] != "default") {
					t.Fatal(text, args)
				}
				if err := test.results[len(calls)-1]; err != nil {
					return row{}, err
				}
				return row{ID: 7}, nil
			}
			s := record.NewStoreFor("", "books", nil, []string{"title", "note"}, nil, scan, arel.ClockTimestamp[row]())
			match := s.Table().Where(arel.Column[row, string]("title").Eq("key")).CreateWith(arel.Column[row, string]("note").Set("default"))
			find := s.CreateOrFind
			if test.readFirst {
				find = s.FindOrCreate
			}
			got, created, err := find(t.Context(), 0, record.Lookup[row]{Match: match})
			if !errors.Is(err, test.err) || created != test.created || !slices.Equal(calls, test.want) || err == nil && got.ID != 7 {
				t.Fatal(calls, got, created, err)
			}
		})
	}
}
