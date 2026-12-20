package recordgen_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/recordgen"
	"github.com/mbriggs/grail/schema"
)

func TestAssociations(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t)
	ctx := t.Context()
	conn, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	const ns = "assoc"
	_, err = conn.Exec(ctx, "CREATE SCHEMA "+ns+"; SET search_path="+ns+`;
 CREATE TABLE people(id bigint PRIMARY KEY, manager_id bigint REFERENCES people);
 CREATE TABLE openings(id int PRIMARY KEY, day daterange NOT NULL, hours tsrange NOT NULL,
   available tstzmultirange NOT NULL);
 INSERT INTO openings VALUES(1, '[2024-02-29,2024-03-01)', '[2024-02-29 23:00,2024-03-01 02:00)',
   '{[2024-02-29 23:00Z,2024-03-01 00:00Z),[2024-03-01 01:00Z,2024-03-01 02:00Z)}'),
   (2,'empty','empty','{}');
 ALTER TABLE openings
   ALTER day SET DEFAULT '[2024-02-29,2024-02-29]',
   ALTER hours SET DEFAULT '[2024-02-29 23:00,2024-03-01 02:00)',
   ALTER available SET DEFAULT '{[2024-03-01 03:00+02,2024-03-01 03:30+02),[2024-03-01 03:30+02,2024-03-01 04:00+02),[2024-02-29 23:00Z,2024-03-01 00:00Z)}',
   ADD seats int4range DEFAULT '(0,10]',
   ADD blocks int8multirange DEFAULT '{(,-9223372036854775807),[9223372036854775806,)}',
   ADD gaps int4multirange NOT NULL DEFAULT '{}',
   ADD windows daterange[] NOT NULL DEFAULT '{"empty","(,)", "[-infinity,infinity]"}',
   ADD fee numrange NOT NULL DEFAULT '(0.001,123456789123456789123456789.0001]',
   ADD upcoming daterange DEFAULT daterange(current_date, NULL);
 CREATE TABLE appointments(day date, starts timestamp, booked timestamptz, slots timestamp[],
   updated_at timestamptz, lock_version bigint NOT NULL DEFAULT 0,
   PRIMARY KEY(day, starts, booked, slots));
 ALTER TABLE appointments ADD days daterange NOT NULL DEFAULT '[2024-02-29,)',
   ADD windows tsrange[] NOT NULL DEFAULT ARRAY['[2024-02-29 23:00,)'::tsrange],
   ADD reservations tstzmultirange NOT NULL DEFAULT '{[2024-02-29 23:00Z,)}';
 INSERT INTO appointments VALUES('2024-02-29', '2024-02-29 23:00', '2024-02-29 23:00Z', ARRAY[timestamp '2024-02-29 23:00']);
 CREATE TABLE rates(amount numeric(12,3) PRIMARY KEY, spread numeric(12,3) NOT NULL DEFAULT 1.25, offers numeric[] NOT NULL DEFAULT ARRAY[1.250], updated_at timestamptz, lock_version bigint NOT NULL DEFAULT 0);
 ALTER TABLE rates ADD band numrange NOT NULL DEFAULT '[1.250,2.5)',
   ADD bands numrange[] NOT NULL DEFAULT ARRAY['[1.250,)'::numrange],
   ADD tiers nummultirange NOT NULL DEFAULT '{(,1.250],[3,4)}',
   ADD plans nummultirange[] NOT NULL DEFAULT ARRAY['{[1.250,2)}'::nummultirange];
 INSERT INTO rates VALUES (1.25),(1.26);
 CREATE TABLE terms(duration interval, breaks interval[], renewed interval NOT NULL DEFAULT '1 month',
   updated_at timestamptz, lock_version bigint NOT NULL DEFAULT 0, PRIMARY KEY(duration, breaks));
 INSERT INTO terms VALUES ('1 month', ARRAY[interval '-1 microsecond']);
 CREATE TABLE samples(single real, reading double precision, xs real[], ys double precision[],
   updated_at timestamptz, lock_version bigint NOT NULL DEFAULT 0,
   PRIMARY KEY(single, reading, xs, ys));
 INSERT INTO samples VALUES ('NaN','NaN','{NaN,-0}','{1,NaN}'), ('NaN','NaN','{NaN,0}','{2,NaN}');
 CREATE TABLE observations(id int PRIMARY KEY, single real, reading double precision, xs real[], ys double precision[],
   FOREIGN KEY(single, reading, xs, ys) REFERENCES samples);
 INSERT INTO observations VALUES (1,'NaN','NaN','{NaN,0}','{1,NaN}');
 CREATE TABLE prices(amount numeric PRIMARY KEY, updated_at timestamptz);
 INSERT INTO prices VALUES(1.25), (2.25);
 CREATE TABLE quotes(id int PRIMARY KEY, price_id numeric NOT NULL REFERENCES prices);
 INSERT INTO quotes VALUES(1,1.25),(2,2.25);
 CREATE TABLE segments(parts bytea[] PRIMARY KEY);
 INSERT INTO segments VALUES(ARRAY['abc'::bytea,'def'::bytea]);
 CREATE TABLE routes(path int[] PRIMARY KEY, contains text NOT NULL, updated_at timestamptz);
 CREATE TABLE stops(id int PRIMARY KEY, route_id int[] REFERENCES routes);
 INSERT INTO routes VALUES(ARRAY[1,2], 'north'), (ARRAY[3,2], 'south');
 INSERT INTO stops VALUES(1,ARRAY[1,2]), (2,ARRAY[3,2]);
 CREATE TABLE profiles(person_id bigint UNIQUE REFERENCES people, bio text, person text);
 CREATE TABLE photos(id int PRIMARY KEY,profile_id bigint REFERENCES profiles(person_id),
   original bytea NOT NULL, preview bytea);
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
 INSERT INTO photos VALUES(1,1,'large','small'),(2,1,'second',NULL);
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
	tables, err := schema.Inspect(ctx, conn.Conn(), ns)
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
	if _, throughErr := recordgen.Source("models", tables, recordgen.Through{Owner: "missing_people", Via: "Memberships", Source: "Team"}); throughErr == nil || !strings.Contains(throughErr.Error(), "unknown owner table") {
		t.Fatalf("missing through owner: %v", throughErr)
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
	copyModelTest(t, filepath.Join(dir, "preload_revision_test.go"))
	runGeneratedTest(t, "grail.test/pgassoc", dir, "GRAIL_TEST_URL="+db.Config().ConnString())
}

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
	data, err := target.Source("models", []schema.Table{
		{Name: "people", Columns: []schema.Column{col("id")}},
		{Name: "posts", PrimaryKey: []string{"id"}, Columns: []schema.Column{col("id"), col("person_id"), col("editor_id")}, ForeignKeys: []schema.ForeignKey{fk("person_id", "people"), fk("editor_id", "people")}},
		{Name: "comments", Columns: []schema.Column{col("id"), col("post_id")}, ForeignKeys: []schema.ForeignKey{fk("post_id", "posts")}},
	}, recordgen.Through{Owner: "people", Via: "Posts", Source: "Comments"}, recordgen.Through{Owner: "people", Via: "Posts", Source: "Editor"})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	src, calls := filepath.Join(dir, "records.gen.go"), filepath.Join(dir, "calls.go")
	if writeFileErr := os.WriteFile(src, data, 0600); writeFileErr != nil {
		t.Fatal(writeFileErr)
	}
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
	if writeFileErr := os.WriteFile(calls, []byte(invalid), 0600); writeFileErr != nil {
		t.Fatal(writeFileErr)
	}
	out, err := exec.CommandContext(t.Context(), "go", "test", "-gcflags=-e", src, calls).CombinedOutput()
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
