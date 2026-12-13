package recordgen_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"grail/recordgen"
	"grail/schema"
)

func TestAssociations(t *testing.T) {
	raw := os.Getenv("GRAIL_TEST_URL")
	if raw == "" {
		t.Skip("set GRAIL_TEST_URL for PostgreSQL tests")
	}
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	ns := fmt.Sprintf("assoc_%d", time.Now().UnixNano())
	_, err = conn.Exec(ctx, "CREATE SCHEMA "+ns+"; SET search_path="+ns+`;
 CREATE TABLE people(id bigint PRIMARY KEY, manager_id bigint REFERENCES people);
 CREATE TABLE routes(path int[] PRIMARY KEY, contains text);
 INSERT INTO routes VALUES(ARRAY[1,2], 'north');
 CREATE TABLE profiles(person_id bigint UNIQUE REFERENCES people, bio text, person text);
 CREATE TABLE photos(id int PRIMARY KEY,profile_id bigint REFERENCES profiles(person_id));
 CREATE TABLE posts(id int PRIMARY KEY, person_id bigint REFERENCES people, editor_id bigint REFERENCES people);
 CREATE TABLE comments(id int PRIMARY KEY,post_id int REFERENCES posts);
 CREATE TABLE teams(id int PRIMARY KEY, org text,code int, UNIQUE(org,code));
 CREATE TABLE registrations(person_id bigint REFERENCES people, team_id int REFERENCES teams, PRIMARY KEY(team_id,person_id));
 CREATE TABLE badges(id int PRIMARY KEY,org text,code int, FOREIGN KEY(org,code) REFERENCES teams(org,code));
 CREATE UNIQUE INDEX badges_org ON badges(org COLLATE "C" DESC NULLS FIRST) INCLUDE(code);
 CREATE TABLE passes(id int PRIMARY KEY,org text,code int, FOREIGN KEY(org,code) REFERENCES teams(org,code));
 CREATE UNIQUE INDEX passes_org ON passes(org text_pattern_ops);
 CREATE TABLE memberships(person_id bigint REFERENCES people, org text, code int, active boolean NOT NULL DEFAULT true, FOREIGN KEY(org,code) REFERENCES teams(org,code));
 CREATE TABLE enrollments(person_id bigint REFERENCES people, org text, code int, active boolean NOT NULL DEFAULT true, FOREIGN KEY(org,code) REFERENCES teams(org,code), CONSTRAINT enrollment_pair UNIQUE(org,person_id,code));
 CREATE TABLE players(id int PRIMARY KEY, org text,code int,FOREIGN KEY(org,code) REFERENCES teams(org,code));
 INSERT INTO people VALUES(1,NULL),(2,1),(3,1);
 INSERT INTO profiles VALUES(1,'one',NULL);
 INSERT INTO photos VALUES(1,1),(2,1);
 INSERT INTO posts VALUES(11,1,2),(12,1,3),(13,2,NULL),(14,NULL,NULL);
 INSERT INTO comments VALUES(21,11),(22,11),(23,12);
 INSERT INTO teams VALUES(1,'a',1),(2,'b',2),(3,'b',1);
 INSERT INTO enrollments VALUES(1,'a',1,true),(1,'b',2,true),(2,'a',1,true);
 INSERT INTO badges VALUES(1,'a',1);
 INSERT INTO memberships VALUES(1,'a',1,true),(1,'a',1,false),(1,'b',2,true),(2,'a',1,true),(2,NULL,NULL,true);
 INSERT INTO players VALUES(1,'a',1),(2,'b',2),(3,'b',1),(4,'b',NULL);`)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Exec(context.Background(), "DROP SCHEMA "+ns+" CASCADE")
	tables, err := schema.Inspect(ctx, conn, ns)
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		for _, idx := range table.Indexes {
			switch idx.Name {
			case "passes_org", "badges_org":
				if !idx.NonstandardOrder || idx.NonstandardEquality != (idx.Name == "passes_org") {
					t.Errorf("unexpected comparison metadata: %+v", idx)
				}
			}
		}
	}
	data, err := recordgen.Source("models", tables,
		recordgen.Through{Owner: "people", Via: "Memberships", Source: "Team"},
		recordgen.Through{Owner: "teams", Via: "Memberships", Source: "Person"},
		recordgen.Through{Owner: "people", Via: "Enrollments", Source: "Team", Writable: true},
		recordgen.Through{Owner: "teams", Via: "Enrollments", Source: "Person", Writable: true},
		recordgen.Through{Owner: "people", Via: "Registrations", Source: "Team", Writable: true},
		recordgen.Through{Owner: "teams", Via: "Registrations", Source: "Person", Writable: true},
		recordgen.Through{Owner: "people", Via: "Profile", Source: "Photos"},
		recordgen.Through{Owner: "people", Via: "Posts", Source: "Comments"},
		recordgen.Through{Owner: "people", Via: "Posts", Source: "Editor"},
	)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	src, test := filepath.Join(dir, "records.gen.go"), filepath.Join(dir, "association_test.go")
	if err = os.WriteFile(src, data, 0600); err != nil {
		t.Fatal(err)
	}
	cases, err := os.ReadFile("testdata/association_test.go")
	if err != nil {
		t.Fatal(err)
	}
	cases = append(cases, []byte(fmt.Sprintf("\nconst dbSchema = %q\n", ns))...)
	if err = os.WriteFile(test, cases, 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(ctx, "go", "test", "-count=1", src, test).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// A collection source and a scoped path must never expose join-table writes.
func TestThroughTypeErrors(t *testing.T) {
	for _, target := range []recordgen.Target{recordgen.PostgreSQL, recordgen.SQLite} {
		t.Run(string(target), func(t *testing.T) { checkThroughTypeErrors(t, target) })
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
	data, err := target.Source("models", []schema.Table{
		{Name: "people", Columns: []schema.Column{col("id")}},
		{Name: "posts", Columns: []schema.Column{col("id"), col("person_id"), col("editor_id")}, ForeignKeys: []schema.ForeignKey{fk("person_id", "people"), fk("editor_id", "people")}},
		{Name: "comments", Columns: []schema.Column{col("id"), col("post_id")}, ForeignKeys: []schema.ForeignKey{fk("post_id", "posts")}},
	}, recordgen.Through{Owner: "people", Via: "Posts", Source: "Comments"}, recordgen.Through{Owner: "people", Via: "Posts", Source: "Editor"})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	src, calls := filepath.Join(dir, "records.gen.go"), filepath.Join(dir, "calls.go")
	if err := os.WriteFile(src, data, 0600); err != nil {
		t.Fatal(err)
	}
	invalid := `package models
import "grail/record"
var _ = People.CommentsThroughPosts.CreateLink
var _ = People.EditorsThroughPosts.WhereThrough(Posts.ID.Eq(1)).DeleteLinks
var _ = People.CommentsThroughPosts.WhereThrough(Comments.ID.Eq(1))
var _ = People.CommentsThroughPosts.Where(Posts.ID.Eq(1))
var _ = Posts.Preload(People.CommentsThroughPosts)
var _ = People.EditorsThroughPosts.DeleteLinks
var _ = record.Row[Post]{Comments.ID.Set(1)}
var _ = record.Targets[Post]{People.ID}
var _, _ = UpsertPosts(nil,nil,[]record.Row[Comment]{},record.UpsertOptions[Post]{})
func wrongProjection(){ stmt,_:=BuildInsertPosts(nil,record.InsertOptions[Post]{}); _=stmt.Returning(Comments.ID) }
`
	if err := os.WriteFile(calls, []byte(invalid), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.CommandContext(t.Context(), "go", "test", src, calls).CombinedOutput()
	if err == nil {
		t.Fatal("invalid through queries compiled")
	}
	for i := 3; i <= 12; i++ {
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
		_, err := recordgen.Source("models", []schema.Table{
			{Name: "people", Columns: []schema.Column{c("id")}},
			{Name: "jobs", Columns: []schema.Column{c("count"), c(name)}, ForeignKeys: []schema.ForeignKey{{Columns: []string{name}, ReferencedTable: "people", ReferencedColumns: []string{"id"}}}},
		})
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
