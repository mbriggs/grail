package main

import (
	"bytes"
	"go/format"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"text/template"

	"github.com/mbriggs/grail/internal/sqlitefile"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
)

const rosterSchema = `CREATE TABLE users(tenant_id bigint NOT NULL, id bigint NOT NULL, name text NOT NULL, home_id bigint,
 PRIMARY KEY(tenant_id,id) /*home*/);
 CREATE TABLE rooms(tenant_id bigint NOT NULL, id bigint NOT NULL, host_id bigint NOT NULL,
 PRIMARY KEY(tenant_id,id), FOREIGN KEY(tenant_id,host_id) REFERENCES users(tenant_id,id));
 CREATE TABLE memberships(tenant_id bigint NOT NULL, room_id bigint NOT NULL, user_id bigint NOT NULL,
 PRIMARY KEY(tenant_id,room_id,user_id),
 FOREIGN KEY(tenant_id,room_id) REFERENCES rooms(tenant_id,id),
 FOREIGN KEY(tenant_id,user_id) REFERENCES users(tenant_id,id) ON DELETE CASCADE);`
const rosterHome = "FOREIGN KEY(tenant_id,home_id) REFERENCES rooms(tenant_id,id)"
const rosterPostgres = rosterSchema + "ALTER TABLE users ADD " + rosterHome + ";"
const rosterSeed = `INSERT INTO users VALUES (1,1,'Ada',NULL),(2,1,'Dan',NULL),(1,2,'Cam',NULL),(2,2,'Bea',NULL);
 INSERT INTO rooms VALUES(1,1,2),(2,1,2),(1,2,2),(2,2,2),(2,3,2);
 UPDATE users SET home_id=1;
 INSERT INTO memberships VALUES(1,1,1),(2,1,2),(1,2,2),(1,2,1),(2,2,2);`

func TestRailsConnectedRoster(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	db := testdb.Postgres(t)
	if _, err := db.Exec(t.Context(), rosterPostgres+rosterSeed); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "ruby", "-I"+root+"/activemodel/lib", "-I"+root+"/activerecord/lib", "-I"+root+"/activesupport/lib", "testdata/connected/roster.rb")
	cmd.Env = append(os.Environ(), "GRAIL_TEST_URL="+db.Config().ConnString())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

// Both engines see the same cycle and two tenants sharing room and user
// numbers. Splitting the cycle must retain every scalar FK and local inverse.
func TestConnectedPackages(t *testing.T) {
	for _, engine := range []string{"postgres", "sqlite"} {
		t.Run(engine, func(t *testing.T) {
			t.Parallel()
			connectedPackages(t, engine == "sqlite")
		})
	}
}

func connectedPackages(t *testing.T, sqlite bool) {
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	root, err := filepath.Abs("../..")
	must(err)
	env := map[string]string{"DATABASE_URL": "", "GRAIL_SQLITE_PATH": "", "GOWORK": "off"}
	var execute func(string)
	if sqlite {
		path := filepath.Join(t.TempDir(), "roster.db")
		env["GRAIL_SQLITE_PATH"] = path
		db, err := sqlitefile.Open(path, false)
		must(err)
		defer db.Close()
		execute = func(sql string) { _, err := db.ExecContext(ctx, sql); must(err) }
		execute(strings.ReplaceAll(strings.Replace(rosterSchema, "/*home*/", ", "+rosterHome, 1), "bigint", "integer"))
	} else {
		db := testdb.Postgres(t)
		env["DATABASE_URL"] = db.Config().ConnString()
		execute = func(sql string) { _, err := db.Exec(ctx, sql); must(err) }
		execute(rosterPostgres)
	}
	execute(rosterSeed)
	fixture, err := template.ParseFiles("testdata/connected/roster.tmpl")
	must(err)
	var layouts []cli
	for _, split := range []bool{false, true} {
		app := cli{dir: t.TempDir(), env: env}
		layouts = append(layouts, app)
		writeTestModule(t, app.dir, "example.com/roster", root)
		write := func(name string, data []byte) { must(os.WriteFile(app.path(name), data, 0644)) }
		records := `{"package":"rooms","output":"rooms/records.gen.go","through":[{"owner":"rooms","via":"Memberships","source":"User"}]}`
		owner := "rooms"
		if split {
			records = `{"package":"rooms","output":"rooms/records.gen.go","tables":["rooms","memberships"]},{"package":"people","output":"people/records.gen.go"}`
			owner = "people"
		}
		write("grail.json", []byte(`{"records":[`+records+`]}`))
		must(app.run(ctx, []string{"db:generate"}))
		must(app.run(ctx, []string{"db:generate", "--check"}))
		var buf bytes.Buffer
		must(fixture.Execute(&buf, struct{ SQLite, Split bool }{sqlite, split}))
		src, err := format.Source(buf.Bytes())
		must(err)
		write("roster_test.go", src)
		run := func() ([]byte, error) {
			args := []string{"test", "-v", "-trimpath", "-count=1"}
			if raceEnabled {
				args = append(args, "-race")
			}
			cmd := exec.CommandContext(ctx, "go", append(args, ".")...)
			cmd.Dir, cmd.Env = app.dir, app.environ()
			return cmd.CombinedOutput()
		}
		if out, err := run(); err != nil || !bytes.Contains(out, []byte("--- PASS: TestRoster ")) || bytes.Contains(out, []byte("--- SKIP:")) {
			t.Fatalf("split=%t: %v\n%s", split, err, out)
		}
		write("roster_test.go", append(src, []byte("\nvar _ = rooms.Rooms.Memberships.For("+owner+".User{})\n")...))
		out, err := run()
		if err == nil || !bytes.Contains(out, []byte("cannot use "+owner+".User{}")) || !bytes.Contains(out, []byte("as rooms.Room value")) {
			t.Fatalf("wrong owner: %v\n%s", err, out)
		}
		write("roster_test.go", src)
		if !split {
			execute(`INSERT INTO users VALUES (1,1,'Ada',1);
  INSERT INTO memberships VALUES (1,1,1),(1,2,1);`)
		}
	}

	// Changing a remote table should only invalidate its owning package.
	execute("ALTER TABLE users ADD COLUMN nickname text")
	for i, app := range layouts {
		read := func(pkg string) []byte {
			data, err := os.ReadFile(app.path(pkg + "/records.gen.go"))
			must(err)
			return data
		}
		before := read("rooms")
		must(app.run(ctx, []string{"db:generate"}))
		after := read("rooms")
		if i == 0 {
			if !bytes.Contains(after, []byte("Nickname")) {
				t.Fatal("combined package missed edit")
			}
		} else if !bytes.Equal(before, after) || !bytes.Contains(read("people"), []byte("Nickname")) {
			t.Fatal("expected only people to change")
		}
	}
}
