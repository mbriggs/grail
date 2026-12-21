package pg_test

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
)

func TestDeleteLinksCardinality(t *testing.T) {
	ctx := t.Context()
	tx, err := testdb.Postgres(t).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer testdb.Rollback(t, tx)
	_, err = tx.Exec(ctx, `CREATE TEMP TABLE people(id bigint PRIMARY KEY);
		INSERT INTO people VALUES (1),(2),(3);
		CREATE TEMP TABLE follows(follower bigint REFERENCES people, followed bigint REFERENCES people);
		INSERT INTO follows VALUES (1,2),(1,3),(1,3),(2,1),(3,2)`)
	if err != nil {
		t.Fatal(err)
	}

	type person struct{ ID int64 }
	type follow struct{ Follower, Followed int64 }
	key := func(p *person) []arel.Argument {
		return []arel.Argument{arel.Arg("pg_catalog", "int8", p.ID)}
	}
	id := []string{"id"}
	base := record.NewAssociation("Following", pgRelation[person]("", "people"), []string{"follower"}, key, nil).WithParent("people", id)
	path := record.NewThrough(base, pgRelation[follow]("", "follows"), "edge", id, []string{"followed"}, id).WithSource("people", false)
	links := record.NewLinks(path, pgStore[follow]("", "follows", nil, nil, nil), key)
	for _, want := range []int64{1, 0} {
		if n, deleteLinksErr := links.DeleteLinks(ctx, pgdb.Wrap(tx), person{1}, person{2}); deleteLinksErr != nil || n != want {
			t.Fatalf("delete 1→2 got %d, %v, want %d", n, deleteLinksErr, want)
		}
	}
	sp, err := tx.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	n, err := links.DeleteLinks(ctx, pgdb.Wrap(sp), person{1}, person{3})
	var pg *pgconn.PgError
	if n != 0 || !errors.As(err, &pg) || pg.Code != "21000" {
		t.Fatalf("duplicate edge got %d, %v, want cardinality violation", n, err)
	}
	if rollbackErr := sp.Rollback(ctx); rollbackErr != nil {
		t.Fatal(rollbackErr)
	}
	var remaining string
	err = tx.QueryRow(ctx, `SELECT string_agg(follower || '>' || followed, ',' ORDER BY follower, followed) FROM follows`).Scan(&remaining)
	if err != nil || remaining != "1>3,1>3,2>1,3>2" {
		t.Fatal(remaining, err)
	}
}

// Rails' Author.tags reaches a tag through both posts and taggings.
// Preloading keeps one result per path, even across different posts.
func TestRailsNestedThrough(t *testing.T) {
	const setup = `CREATE TEMP TABLE authors(id int PRIMARY KEY);
 CREATE TEMP TABLE posts(id int PRIMARY KEY,author_id int);
 CREATE TEMP TABLE tags(id int PRIMARY KEY);
 CREATE TEMP TABLE taggings(post_id int, tag_id int);
 INSERT INTO authors VALUES(1),(2),(3);
 INSERT INTO posts VALUES(11,1),(12,1),(13,2),(14,2);
 INSERT INTO tags VALUES(1),(2);
 INSERT INTO taggings VALUES(11,2),(11,1),(12,1),(13,2)`
	db, want := railsComparison(t, `
ActiveRecord::Base.connection.execute("`+setup+`")
class Author < ActiveRecord::Base
  has_many :posts
  has_many :tags, through: :posts
end
class Post < ActiveRecord::Base
  has_many :taggings
  has_many :tags, through: :taggings
end
class Tagging < ActiveRecord::Base
  belongs_to :tag
end
class Tag < ActiveRecord::Base; end
authors = Author.order(:id)
direct = authors.map { |a| a.tags.order(:id).ids }
loaded = authors.preload(:tags).map { |a| a.tags.map(&:id).sort }
raise unless direct == loaded
print JSON.generate(loaded)
`)
	ctx := t.Context()
	if _, err := db.Exec(ctx, setup); err != nil {
		t.Fatal(err)
	}
	type tag struct{ ID int32 }
	type post struct {
		Tags     []tag `db:"-"`
		ID       int32
		AuthorID int32 `db:"author_id"`
	}
	type author struct {
		Posts []post `db:"-"`
		ID    int32
	}
	type tagging struct {
		PostID int32 `db:"post_id"`
		TagID  int32 `db:"tag_id"`
	}
	key := func(id int32) []arel.Argument { return []arel.Argument{arel.Arg("pg_catalog", "int4", id)} }
	posts := record.NewAssociation("Posts", pgRelation[post]("", "posts"), []string{"author_id"},
		func(a *author) []arel.Argument { return key(a.ID) }, func(a *author, rows []post) { a.Posts = rows })
	base := record.NewAssociation("Tags", pgRelation[tag]("", "tags"), []string{"post_id"},
		func(p *post) []arel.Argument { return key(p.ID) }, func(p *post, rows []tag) { p.Tags = rows })
	id := []string{"id"}
	tags := record.NewThrough(base, pgRelation[tagging]("", "taggings"), "links", id, []string{"tag_id"}, id)
	q := pgRelation[author]("", "authors").Order(arel.Column[*author, int32]("id").Asc())
	rows, err := q.Preload(posts.Preload(tags)).All(ctx, pgdb.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	var got [][]int32
	for _, a := range rows {
		ids := []int32{}
		for _, p := range a.Posts {
			for _, tag := range p.Tags {
				ids = append(ids, tag.ID)
			}
		}
		slices.Sort(ids)
		got = append(got, ids)
	}
	out, err := json.Marshal(got)
	if err != nil || string(out) != string(want) {
		t.Fatalf("got %s, Rails %s (%v)", out, want, err)
	}
}
