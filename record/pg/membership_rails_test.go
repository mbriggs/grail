package pg_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
)

// Rails retries without prepared statements above the PostgreSQL bind
// limit. Grail can keep one array bind for the whole selection.
func TestRailsMembershipBinds(t *testing.T) {
	db, result := railsComparison(t, `
ActiveRecord::Base.connection.execute("CREATE TABLE people(id bigint PRIMARY KEY);
 INSERT INTO people VALUES (1),(2),(3),(4294967296)")
class Person < ActiveRecord::Base; end
puts [[], [2**32, 2, 2], (2..65537).to_a].map { |ids|
  [Person.where(id: ids).order(:id).ids, Person.where.not(id: ids).order(:id).ids]
}.to_json
`)
	if os.Getenv("GRAIL_RAILS_ROOT") == "" {
		if _, err := db.Exec(t.Context(), `CREATE TABLE people(id bigint PRIMARY KEY); INSERT INTO people VALUES (1),(2),(3),(4294967296)`); err != nil {
			t.Fatal(err)
		}
	}
	large := make([]int64, 1<<16)
	for i := range large {
		large[i] = int64(i + 2)
	}
	inputs := [][]int64{nil, {1 << 32, 2, 2}, large}
	var want [][2][]int64
	if err := json.Unmarshal(result, &want); err != nil || len(want) != len(inputs) {
		t.Fatal(string(result), err)
	}
	type person struct{}
	id := arel.Column[person, int64]("id")
	people := arel.From[person]("", "people").Order(id.Asc())
	for i, values := range inputs {
		p := arel.EqAny(id, values)
		for j, filter := range []arel.Predicate[person]{p, p.Not()} {
			got, err := record.Pluck(t.Context(), pgdb.Wrap(db), id.SelectFrom(people.Where(filter)))
			if err != nil || !slices.Equal(got, want[i][j]) {
				t.Fatalf("%d IDs, negated=%t: got %v, want %v: %v", len(values), j == 1, got, want[i][j], err)
			}
		}
	}
}

func TestRailsMembership(t *testing.T) {
	ctx := t.Context()
	const setup = `CREATE TEMPORARY TABLE seats (aisle text, number integer, label text, PRIMARY KEY(aisle,number));
 INSERT INTO seats VALUES ('A',0,'red'),('A',1,'blue'),('B',1,'red')`
	db, want := railsComparison(t, `
ActiveRecord::Base.connection.execute("`+setup+`")
class Seat < ActiveRecord::Base
 self.primary_key = [:aisle,:number]
end
q = Seat.order(:aisle,:number)
rows = q.to_a
rows.first.label = "edited"
scopes = [q,q.where(label: "red"),q.limit(0),q.limit(2),q.offset(1),q.offset(1).limit(1)]
puts JSON.generate(scopes.map { |s| rows.map { |r| s.include?(r) } })
`)
	if _, err := db.Exec(ctx, setup); err != nil {
		t.Fatal(err)
	}
	type seat struct {
		Aisle  string
		Label  string
		Number int32
	}
	q := pgRelation[seat]("", "seats").WithBatchSchema(&record.BatchSchema[seat]{
		Keys:    []record.BatchKey{{Columns: []string{"aisle", "number"}, Primary: true}},
		Columns: map[string]func(*seat) any{"aisle": func(r *seat) any { return r.Aisle }, "number": func(r *seat) any { return r.Number }},
	}).Order(arel.Column[*seat, string]("aisle").Asc(), arel.Column[*seat, int32]("number").Asc())
	rows, err := q.All(ctx, pgdb.Wrap(db))
	if err != nil || len(rows) != 3 {
		t.Fatal(rows, err)
	}
	rows[0].Label = "edited"
	var results [][]bool
	for _, s := range []record.Relation[seat]{q, q.Where(arel.Column[*seat, string]("label").Eq("red")), q.Limit(0), q.Limit(2), q.Offset(1), q.Offset(1).Limit(1)} {
		var hits []bool
		for _, r := range rows {
			ok, containsErr := s.Contains(ctx, pgdb.Wrap(db), r)
			if containsErr != nil {
				t.Fatal(containsErr)
			}
			hits = append(hits, ok)
		}
		results = append(results, hits)
	}
	got, err := json.Marshal(results)
	if err != nil || !bytes.Equal(got, bytes.TrimSpace(want)) {
		t.Fatalf("Rails %s\nGrail %s (%v)", want, got, err)
	}
}

func TestRailsFindMany(t *testing.T) {
	ctx := t.Context()
	const setup = `CREATE TEMPORARY TABLE seats(id integer PRIMARY KEY, label text);
 INSERT INTO seats VALUES(1,'B'),(2,'D'),(3,'A'),(4,'C')`
	db, want := railsComparison(t, `
ActiveRecord::Base.connection.execute("`+setup+`")
class Seat < ActiveRecord::Base; end
keys=[4,2,4,1,3]
q=Seat.all
ordered=q.order(:label)
scopes=[q,q.offset(1).limit(2),q.offset(3).limit(4),q.offset(7),q.limit(0),ordered,
        ordered.limit(2).offset(1),ordered.offset(3).limit(4),q.where(id: [1,2])]
cases=scopes.map { |s| [s,keys] } + [[q,[]],[q,[1,1]],[q,[1,7]],[q.offset(1),[7,1,2]],[ordered.limit(1),[7,1,2]]]
puts JSON.generate(cases.map do |s,ids|
 begin
  s.find(ids).map(&:id)
 rescue ActiveRecord::RecordNotFound
  nil
 end
end)
`)
	if _, err := db.Exec(ctx, setup); err != nil {
		t.Fatal(err)
	}
	type seat struct {
		Label string
		ID    int32
	}
	q := pgRelation[seat]("", "seats").WithBatchSchema(&record.BatchSchema[seat]{Keys: []record.BatchKey{{Primary: true, Columns: []string{"id"}}}})
	ordered := q.Order(arel.Column[*seat, string]("label").Asc())
	scopes := []record.Relation[seat]{q, q.Offset(1).Limit(2), q.Offset(3).Limit(4), q.Offset(7), q.Limit(0), ordered, ordered.Limit(2).Offset(1), ordered.Offset(3).Limit(4), q.Where(arel.Column[*seat, int32]("id").In(1, 2))}
	var results [][]int32
	lookup := func(scope record.Relation[seat], ids ...int32) {
		t.Helper()
		var keys []record.Key[seat]
		for _, id := range ids {
			keys = append(keys, record.NewKey[seat](arel.Arg("pg_catalog", "int4", id)))
		}
		rows, err := scope.FindMany(ctx, pgdb.Wrap(db), keys...)
		if errors.Is(err, sql.ErrNoRows) {
			results = append(results, nil)
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		values := make([]int32, len(rows))
		for i, r := range rows {
			values[i] = r.ID
		}
		results = append(results, values)
	}
	for _, s := range scopes {
		lookup(s, 4, 2, 4, 1, 3)
	}
	lookup(q)
	lookup(q, 1, 1)
	lookup(q, 1, 7)
	lookup(q.Offset(1), 7, 1, 2)
	lookup(ordered.Limit(1), 7, 1, 2)
	got, err := json.Marshal(results)
	if err != nil || !bytes.Equal(got, bytes.TrimSpace(want)) {
		t.Fatalf("Rails %s\nGrail %s (%v)", want, got, err)
	}
}

func TestRailsGroupedMembership(t *testing.T) {
	ctx := t.Context()
	const setup = `CREATE TEMPORARY TABLE authors(id integer PRIMARY KEY, name text);
 CREATE TEMPORARY TABLE posts(id integer PRIMARY KEY, author_id integer);
 INSERT INTO authors VALUES(1,'a'),(2,'b'),(3,'c'),(4,'d');
 INSERT INTO posts VALUES(1,1),(2,1),(3,2),(4,3),(5,3),(6,3)`
	db, want := railsComparison(t, `
ActiveRecord::Base.connection.execute("`+setup+`")
class Author < ActiveRecord::Base
 has_many :posts
end
class Post < ActiveRecord::Base; end
authors = Author.order(:id).to_a
q = Author.joins(:posts).group(:id).having("COUNT(*) > 1").order(:id)
hits = [q,q.limit(1),q.offset(1),q.limit(0)].map { |s| authors.map { |a| s.include?(a) } }
updated = q.limit(1).update_all(name: "changed")
deleted = q.offset(1).delete_all
puts JSON.generate([hits,updated,deleted,Author.order(:id).pluck(:name)])
`)
	if _, err := db.Exec(ctx, setup); err != nil {
		t.Fatal(err)
	}
	type author struct {
		Name string
		ID   int32
	}
	type post struct{}
	id := arel.Column[*author, int32]("id")
	base := pgRelation[author]("", "authors").WithBatchSchema(&record.BatchSchema[author]{
		Keys:    []record.BatchKey{{Columns: []string{"id"}, Primary: true}},
		Columns: map[string]func(*author) any{"id": func(a *author) any { return a.ID }},
	})
	posts := arel.From[*post]("", "posts")
	q := base.Join(arel.On(id, posts, arel.Column[*post, int32]("author_id"))).GroupBy(id).Having(arel.Count[*author]().Gt(1)).Order(id.Asc())
	var results [][]bool
	for _, scope := range []record.Relation[author]{q, q.Limit(1), q.Offset(1), q.Limit(0)} {
		var hits []bool
		for i := int32(1); i <= 4; i++ {
			hit, err := scope.Contains(ctx, pgdb.Wrap(db), author{ID: i})
			if err != nil {
				t.Fatal(err)
			}
			hits = append(hits, hit)
		}
		results = append(results, hits)
	}
	key := func(i int32) record.Key[author] { return record.NewKey[author](arel.Arg("pg_catalog", "int4", i)) }
	rows, err := q.FindMany(ctx, pgdb.Wrap(db), key(3), key(1))
	if err != nil || len(rows) != 2 || rows[0].Name != "a" || rows[1].Name != "c" {
		t.Fatal(rows, err)
	}

	updated, err := q.Limit(1).UpdateAll(ctx, pgdb.Wrap(db), arel.Column[*author, string]("name").Set("changed"))
	if err != nil {
		t.Fatal(err)
	}
	deleted, err := q.Offset(1).DeleteAll(ctx, pgdb.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	remaining, err := base.Order(id.Asc()).All(ctx, pgdb.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, a := range remaining {
		names = append(names, a.Name)
	}
	got, err := json.Marshal([]any{results, updated, deleted, names})
	if err != nil || !bytes.Equal(got, bytes.TrimSpace(want)) {
		t.Fatalf("Rails %s\nGrail %s (%v)", want, got, err)
	}
}

// Active Record checks the total result size. Keep this difference from
// Grail's per-key check visible even when the two counts happen to match.
func TestRailsDuplicateFindMany(t *testing.T) {
	_, out := railsComparison(t, `
ActiveRecord::Base.connection.execute("CREATE TEMP TABLE seats(id integer PRIMARY KEY); INSERT INTO seats VALUES (1),(2)")
class Seat < ActiveRecord::Base; end
scope = Seat.joins("CROSS JOIN (VALUES(1),(2)) AS copies(n)").where(id: 1)
print JSON.generate([scope, scope.order(:id)].map do |q|
  begin
    q.find([1,2]).map(&:id)
  rescue ActiveRecord::RecordNotFound
    nil
  end
end)
`)
	if string(out) != "[[1,1],[1,1]]" {
		t.Fatalf("Rails duplicate behavior changed: %s", out)
	}
}
