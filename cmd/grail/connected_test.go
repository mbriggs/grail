package main

import (
	"bytes"
	"go/format"
	"os"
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
const channelSchema = `
 CREATE TABLE channels(tenant_id bigint NOT NULL, code citext NOT NULL, visible bigint NOT NULL,
 PRIMARY KEY(tenant_id,code));
 CREATE TABLE subscriptions(id bigint NOT NULL PRIMARY KEY, tenant_id bigint NOT NULL, code citext NOT NULL,
 FOREIGN KEY(tenant_id,code) REFERENCES channels(tenant_id,code));
 CREATE TABLE room_features(tenant_id bigint NOT NULL, room_id bigint NOT NULL, code citext NOT NULL, enabled bigint NOT NULL,
 PRIMARY KEY(tenant_id,room_id), FOREIGN KEY(tenant_id,room_id) REFERENCES rooms(tenant_id,id),
 FOREIGN KEY(tenant_id,code) REFERENCES channels(tenant_id,code));`
const rosterPostgres = rosterSchema + "ALTER TABLE users ADD " + rosterHome + "; CREATE EXTENSION citext;" + channelSchema
const rosterSeed = `INSERT INTO users VALUES (1,1,'Ada',NULL),(2,1,'Dan',NULL),(1,2,'Cam',NULL),(2,2,'Bea',NULL);
 INSERT INTO rooms VALUES(1,1,2),(2,1,2),(1,2,2),(2,2,2),(2,3,2);
 UPDATE users SET home_id=1 WHERE name <> 'Dan';
 INSERT INTO memberships VALUES(1,1,1),(2,1,2),(1,2,2),(1,2,1),(2,2,2);
 INSERT INTO channels VALUES(1,'News',1),(2,'NEWS',1),(1,'Private',0),(2,'PRIVATE',1);
 INSERT INTO room_features VALUES(1,1,'News',1),(1,2,'Private',1),(2,1,'NEWS',0),(2,2,'NEWS',1);
 INSERT INTO subscriptions VALUES(1,1,'news'),(2,1,'NEWS'),(3,2,'news'),(4,1,'private'),(5,1,'news'),(6,1,'News');`

func TestRailsConnectedRoster(t *testing.T) {
	runRailsConnected(t, rosterPostgres+rosterSeed, "roster.rb")
}

func runRailsConnected(t *testing.T, sql, script string) {
	t.Helper()
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	db := testdb.Postgres(t)
	if _, err := db.Exec(t.Context(), sql); err != nil {
		t.Fatal(err)
	}
	cmd := testcases.Ruby(t.Context(), "-I"+root+"/activemodel/lib", "-I"+root+"/activerecord/lib", "-I"+root+"/activesupport/lib", "testdata/connected/"+script)
	cmd.Env = append(os.Environ(), "GRAIL_TEST_URL="+db.Config().ConnString())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

// Both engines see the same cycle and two tenants sharing room and user
// numbers. Splitting the cycle must retain every scalar FK and local inverse.
func TestConnectedPackages(t *testing.T) {
	t.Parallel()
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
		db, openErr := sqlitefile.Open(path, false)
		must(openErr)
		defer testcases.Close(t, db)
		execute = func(sql string) { _, opErr := db.ExecContext(ctx, sql); must(opErr) }
		// Only the parent declares NOCASE. Its comparison governs the FK.
		channels := strings.Replace(channelSchema, "citext", "text COLLATE NOCASE", 1)
		channels = strings.ReplaceAll(channels, "citext", "text")
		schema := strings.Replace(rosterSchema, "/*home*/", ", "+rosterHome, 1)
		execute("PRAGMA foreign_keys=ON;" + strings.ReplaceAll(schema+channels, "bigint", "integer"))
	} else {
		db := testdb.Postgres(t)
		env["DATABASE_URL"] = db.Config().ConnString()
		execute = func(sql string) { _, execErr := db.Exec(ctx, sql); must(execErr) }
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
		write := func(name string, data []byte) { must(os.WriteFile(app.path(name), data, 0600)) }
		const feature = `{"owner":"rooms","via":"RoomFeature","source":"Channel"}`
		records := `{"package":"rooms","output":"rooms/records.gen.go","through":[` + feature + `,
    {"owner":"rooms","via":"Memberships","source":"User"},
    {"owner":"users","via":"Room","source":"RoomFeature"},
    {"owner":"room_features","via":"Room","source":"User"},
    {"owner":"subscriptions","via":"Channel","source":"RoomFeatures"}]}`
		owner := "rooms"
		if split {
			records = `{"package":"rooms","output":"rooms/records.gen.go","tables":["rooms","memberships","channels","room_features"],"through":[` + feature + `]},{"package":"people","output":"people/records.gen.go"}`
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
			args := []string{"test", "-v", "-trimpath", "-count=1", "-gcflags=example.com/roster/...=-N -l -dwarf=false", "-ldflags=-s -w"}
			if raceEnabled {
				args = append(args, "-race")
			}
			cmd := testcases.GoCommand(ctx, append(args, ".")...)
			cmd.Dir, cmd.Env = app.dir, app.environ()
			return cmd.CombinedOutput()
		}
		if out, runErr := run(); runErr != nil || !bytes.Contains(out, []byte("--- PASS: TestRoster ")) || bytes.Contains(out, []byte("--- SKIP:")) {
			t.Fatalf("split=%t: %v\n%s", split, runErr, out)
		}
		write("roster_test.go", append(src, []byte("\nvar _ = rooms.Rooms.Memberships.For(&"+owner+".User{})\n")...))
		out, err := run()
		if err == nil || !bytes.Contains(out, []byte("cannot use &"+owner+".User{}")) || !bytes.Contains(out, []byte("as *rooms.Room value")) {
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
