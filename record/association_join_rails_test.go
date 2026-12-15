package record_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"grail/arel"
	"grail/record"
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
	type section struct{ ID int32 }
	q := record.From[section]("", "sections")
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
		ids, err := record.Pluck(ctx, db, id.SelectFrom(scope))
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
	q := record.From[row]("", "items")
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
