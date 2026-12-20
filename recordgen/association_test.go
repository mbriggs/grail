package recordgen_test

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/recordgen"
	"github.com/mbriggs/grail/schema"
)

// A collection source and a scoped path must never expose join-table writes.
func TestThroughTypeErrors(t *testing.T) {
	t.Parallel()
	runCase := testcases.Expect(t, 2)
	for _, target := range []recordgen.Target{recordgen.PostgreSQL, recordgen.SQLite} {
		runCase(string(target), func(t *testing.T) {
			t.Parallel()
			checkThroughTypeErrors(t, target)
		})
	}
}
func checkThroughTypeErrors(t *testing.T, target recordgen.Target) {

	col := func(name string) schema.Column {
		if target == recordgen.SQLite {
			return schema.Column{Name: name, Type: "INTEGER"}
		}
		return schema.Column{Name: name, TypeSchema: "pg_catalog", Type: "int8"}
	}
	fk := func(name, parent string) schema.ForeignKey {
		return schema.ForeignKey{Name: name, Columns: []string{name}, ReferencedTable: parent, ReferencedColumns: []string{"id"}}
	}
	data, err := target.Generate("models", []schema.Table{
		{Name: "people", Columns: []schema.Column{col("id")}},
		{Name: "posts", PrimaryKey: []string{"id"}, Columns: []schema.Column{col("id"), col("person_id"), col("editor_id")}, ForeignKeys: []schema.ForeignKey{fk("person_id", "people"), fk("editor_id", "people")}},
		{Name: "comments", Columns: []schema.Column{col("id"), col("post_id")}, ForeignKeys: []schema.ForeignKey{fk("post_id", "posts")}},
	}, recordgen.Options{Through: []recordgen.Through{
		{Owner: "people", Via: "Posts", Source: "Comments"},
		{Owner: "people", Via: "Posts", Source: "Editor"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	src, calls := filepath.Join(dir, "records.gen.go"), filepath.Join(dir, "calls.go")
	writeModelFile(t, dir, "records.gen.go", data)
	invalid := `package models
import ("github.com/mbriggs/grail/record"; "github.com/mbriggs/grail/arel")
var _ arel.Predicate[Post] = Posts.ID.Eq(1)
var _ = Posts.Where(arel.Column[*Comment, int64]("id").Eq(1))
var _, _ = Posts.Find(nil, nil, "wrong key")
var _, _ = Posts.Update(nil, nil, 1, Comments.ID.Set(1))
var _, _ = Posts.Where(Posts.ID.Eq(1)).Destroy(nil, nil, 1)
var _, _ = People.Find(nil, nil, 1)
var _ = Posts.Diff(&Post{}, &Comment{})
var _, _ = Posts.Original(Comment{})
var _ = Posts.Changes(Post{}).Changed(Comments.ID)
var _ = People.Posts.For(&Person{}).Where(Posts.ID.Eq(1)).Save
var _ = People.Posts.Where(Posts.ID.Eq(1)).For(&Person{}).Create
var _ = People.CommentsThroughPosts.For(&Person{}).Update
var _ = Posts.Person.For(&Post{}).Save
var _,_ = People.Posts.For(&Person{}).Save(nil,nil,Comment{})
var _ = People.CommentsThroughPosts.CreateLink
var _ = People.EditorsThroughPosts.WhereThrough(Posts.ID.Eq(1)).DeleteLinks
var _ = People.CommentsThroughPosts.WhereThrough(Comments.ID.Eq(1))
var _ = People.CommentsThroughPosts.Where(Posts.ID.Eq(1))
var _ = Posts.Preload(People.CommentsThroughPosts)
var _ = People.EditorsThroughPosts.DeleteLinks
var _ = record.Row[Post]{Comments.ID.Set(1)}
var _ = record.Targets[Post]{People.ID}
var _, _ = Posts.UpsertAll(nil,nil,[]record.Row[Comment]{},record.UpsertOptions[Post]{})
func wrongProjection(){ stmt,_:=Posts.BuildInsert(nil,record.InsertOptions[Post]{}); _=stmt.Returning(Comments.ID) }
`
	writeModelFile(t, dir, "calls.go", []byte(invalid))
	out, err := testcases.GoCommand(t.Context(), "test", "-gcflags=-e", src, calls).CombinedOutput()
	if err == nil {
		t.Fatal("invalid through queries compiled")
	}
	for i := 3; i <= strings.Count(invalid, "\n"); i++ {
		if !strings.Contains(string(out), fmt.Sprintf("calls.go:%d:", i)) {
			t.Fatalf("missing diagnostic for line %d: %s", i, out)
		}
	}
}

func TestAssociationNames(t *testing.T) {
	c := func(name string) schema.Column {
		return schema.Column{Name: name, TypeSchema: "pg_catalog", Type: "int8"}
	}
	for _, name := range []string{"_id", "count_column_id"} {
		_, err := recordgen.PostgreSQL.Generate("models", []schema.Table{
			{Name: "people", Columns: []schema.Column{c("id")}},
			{Name: "jobs", Columns: []schema.Column{c("count"), c(name)}, ForeignKeys: []schema.ForeignKey{{Columns: []string{name}, ReferencedTable: "people", ReferencedColumns: []string{"id"}}}},
		}, recordgen.Options{Associations: true})
		if err != nil {
			t.Error(name, err)
		}
	}
}

func TestGroupingFieldNames(t *testing.T) {
	for name, want := range map[string]string{"group_by": "GroupByColumn", "having": "HavingColumn"} {
		if got := recordgen.QueryField(name); got != want {
			t.Fatal(name, got, want)
		}
	}
}
