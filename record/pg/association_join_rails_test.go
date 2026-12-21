package pg_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
)

func TestRailsAssociationJoins(t *testing.T) {
	const setup = `CREATE TEMP TABLE sections(id int PRIMARY KEY,parent_id int REFERENCES sections);
 INSERT INTO sections VALUES (1,NULL),(2,1),(3,1),(4,2),(5,NULL)`
	db, want := railsComparison(t, `
ActiveRecord::Base.connection.execute("`+setup+`")
class Section < ActiveRecord::Base
 belongs_to :parent, class_name: "Section", optional: true
 has_many :children, class_name: "Section", foreign_key: :parent_id
 has_many :older_children, -> { where(id: 4..) }, class_name: "Section", foreign_key: :parent_id
end
q = Section.order(:id)
scopes = [
  q.where.associated(:children), q.where.associated(:parent),
  q.where.associated(:parent, :children), q.where.missing(:parent),
  q.where.missing(:children), q.where.missing(:older_children)
]
puts JSON.generate(scopes.map { |s| s.pluck(:id) })
`)
	ctx := t.Context()
	if _, err := db.Exec(ctx, setup); err != nil {
		t.Fatal(err)
	}
	type section struct {
		ParentID *int32 `db:"parent_id"`
		ID       int32
	}
	q := pgRelation[section]("", "sections")
	id := arel.Column[*section, int32]("id")
	children := record.NewAssociation[section]("Children", q, []string{"parent_id"}, nil, nil).WithParentKeys([]string{"id"})
	parent := record.NewAssociation[section]("Parent", q, []string{"id"}, nil, nil).WithForeignKeys([]string{"parent_id"})
	q = q.As("owner").Order(id.Asc())
	missing := func(a record.Association[section, section]) record.Relation[section] {
		return q.Join(a.Join("related").Left()).Where(arel.Ref[*section]("related", id).IsNull())
	}
	var results [][]int32
	for _, scope := range []record.Relation[section]{
		q.Join(children.Join("children")),
		q.Join(parent.Join("parent")),
		q.Join(parent.Join("parent")).Join(children.Join("children")),
		missing(parent),
		missing(children),
		missing(children.Where(id.Expr().Gt(3))),
	} {
		ids, err := record.Pluck(ctx, pgdb.Wrap(db), id.SelectFrom(scope))
		if err != nil {
			t.Fatal(err)
		}
		results = append(results, ids)
	}
	got, err := json.Marshal(results)
	if err != nil || !bytes.Equal(got, bytes.TrimSpace(want)) {
		t.Fatalf("Rails %s Grail %s (%v)", want, got, err)
	}
}

func TestAssociationJoinMetadata(t *testing.T) {
	type row struct{}
	q := pgRelation[row]("", "items")
	edge := record.NewAssociation[row]("Parent", q, []string{"id"}, nil, nil)
	for _, join := range []arel.Join[*row]{
		edge.Join("parent"),
		edge.WithForeignKeys([]string{"a", "b"}).Join("parent"),
		edge.WithParentKeys([]string{"id"}).Join(""),
	} {
		if _, _, err := q.Join(join).Query().Build(); err == nil {
			t.Fatal("accepted an incomplete association join")
		}
	}
}

// Two matches for the first owner must not consume both slots in the page.
// Loading all children and loading just the matches are separate decisions.
func TestRailsFilteredPreload(t *testing.T) {
	const setup = `CREATE TEMP TABLE sections(id int PRIMARY KEY);
 CREATE TEMP TABLE articles(id int PRIMARY KEY,section_id int,visible boolean);
 INSERT INTO sections VALUES (1),(2),(3),(4);
 INSERT INTO articles VALUES (1,1,true),(2,1,false),(3,1,true),(4,2,false),(5,3,true),(6,4,true)`
	db, want := railsComparison(t, `
ActiveRecord::Base.connection.execute("`+setup+`")
class Article < ActiveRecord::Base; end
class Section < ActiveRecord::Base
  has_many :articles
end
page = Section.order(:id).limit(2)
scopes = [
  page.joins(:articles).where(articles: {visible: true}).distinct.preload(:articles),
  page.includes(:articles).where(articles: {visible: true}),
  page.eager_load(:articles).where(articles: {visible: true}),
  page.includes(:articles).references(:articles).where("articles.visible")
]
results = scopes.map { |q| q.map { |s|
  raise unless s.association(:articles).loaded?
  [s.id, *s.articles.map(&:id).sort]
} }
raise unless results.drop(1).uniq.size == 1
puts JSON.generate(results.take(2))
`)
	ctx := t.Context()
	if _, err := db.Exec(ctx, setup); err != nil {
		t.Fatal(err)
	}
	type article struct {
		ID        int32
		SectionID int32 `db:"section_id"`
		Visible   bool
	}
	type section struct {
		Articles []article `db:"-"`
		ID       int32
	}
	articles := record.NewAssociation("Articles", pgRelation[article]("", "articles"), []string{"section_id"},
		func(s *section) []arel.Argument { return []arel.Argument{arel.Arg("pg_catalog", "int4", s.ID)} },
		func(s *section, rows []article) { s.Articles = rows }).WithParentKeys([]string{"id"})
	visible := articles.Where(arel.Column[*article, bool]("visible").Eq(true))
	page := pgRelation[section]("", "sections").Join(visible.Join("matching")).Distinct().
		Order(arel.Column[*section, int32]("id").Asc()).Limit(2)
	var results [][][]int32
	for _, load := range []record.Association[section, article]{articles, visible} {
		rows, err := page.Preload(load.Order(arel.Column[*article, int32]("id").Asc())).All(ctx, pgdb.Wrap(db))
		if err != nil {
			t.Fatal(err)
		}
		var owners [][]int32
		for _, row := range rows {
			ids := []int32{row.ID}
			for _, a := range row.Articles {
				ids = append(ids, a.ID)
			}
			owners = append(owners, ids)
		}
		results = append(results, owners)
	}
	got, err := json.Marshal(results)
	if err != nil || !bytes.Equal(got, bytes.TrimSpace(want)) {
		t.Fatalf("Rails %s Grail %s (%v)", want, got, err)
	}
}
