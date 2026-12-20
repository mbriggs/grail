package recordgen_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/recordgen"
	"github.com/mbriggs/grail/schema"
	"github.com/mbriggs/grail/schema/sqlite"
)

func TestSQLiteFunctionTarget(t *testing.T) {
	// Hand-built tables may omit Engine. Their functions still require PostgreSQL.
	table := schema.Table{
		Name:      "items",
		Columns:   []schema.Column{{Name: "id", Type: "INTEGER"}},
		Functions: []schema.Function{{Name: "find_items"}},
	}
	src, err := recordgen.SQLite.Source("models", []schema.Table{table})
	if len(src) != 0 || err == nil || !strings.Contains(err.Error(), "find_items") {
		t.Fatalf("expected a diagnostic naming find_items and no source, got %v and %d bytes", err, len(src))
	}
}

func TestSQLiteIndexUsesGenerationTarget(t *testing.T) {
	tables := []schema.Table{{
		Name:    "items",
		Columns: []schema.Column{{Name: "code", Type: "INTEGER"}},
		Indexes: []schema.Index{{Name: "item_key", Valid: true, Unique: true, Columns: []string{"code"}, ConflictTarget: "(code)"}},
	}}
	src, err := recordgen.SQLite.Source("models", tables)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "Dialect: arel.SQLite") || tables[0].Engine != "" {
		t.Fatalf("unexpected engine %q or index dialect in %s", tables[0].Engine, src)
	}
}

func TestSQLiteAssociations(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "catalog.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	_, err = db.ExecContext(t.Context(), `
 PRAGMA foreign_keys=ON;
 CREATE TABLE preferences(id bigint PRIMARY KEY NOT NULL, label text NOT NULL DEFAULT 'O''Connor',
  literal BLOB NOT NULL DEFAULT x'76617262696e6172795f64656661756c74', looks_hex BLOB NOT NULL DEFAULT x'30784445414442454546',
  opens_at DATETIME DEFAULT '2024-02-29 09:30', closes_at TIMESTAMP(6) DEFAULT '2024-02-29T17:45',
  cutoff_at DATETIME DEFAULT "2024-02-29 19:30:00+05:45",
  raw_label BLOB DEFAULT '0xDEADBEEF', raw_count BLOB DEFAULT 007, raw_rate BLOB DEFAULT 2.75,
  raw_empty BLOB DEFAULT '', raw_name BLOB NOT NULL DEFAULT 'O''Connor',
  empty_bytes BLOB DEFAULT x'', arbitrary BLOB DEFAULT (X'00275CFF'),
  rate double precision NOT NULL DEFAULT 2.78, adjustment double precision DEFAULT -1.25e-6,
  precise double precision DEFAULT '1.0000000000000002', single_value real DEFAULT 1.23456789,
  permissions INTEGER NOT NULL DEFAULT 0xFF_FF, mask INTEGER DEFAULT 0x8000000000000000,
  quota INTEGER DEFAULT 1_000, bias INTEGER DEFAULT - 0xffffffffffffffff,
  quantity INTEGER NOT NULL DEFAULT 3e2, points INTEGER DEFAULT ' 7.5e1 ',
  price REAL DEFAULT "2.75", active INTEGER DEFAULT TRUE, weight REAL NOT NULL DEFAULT TRUE,
  flagged BOOLEAN NOT NULL DEFAULT 't', visible BOOLEAN DEFAULT 'F', daily BOOL DEFAULT ' 1.0 ',
  featured BOOLEAN DEFAULT "true", pinned BOOLEAN DEFAULT (1e0), reviewed BOOLEAN DEFAULT X'31',
  code TEXT NOT NULL DEFAULT 007, status VARCHAR(12) DEFAULT (-0005),
  description TEXT DEFAULT "say ""yes""", archived TEXT DEFAULT FALSE,
  note text DEFAULT 'first
second', enabled boolean NOT NULL DEFAULT '1',
  delta bigint NOT NULL DEFAULT ((-5)), amount bigint DEFAULT ((7)), computed bigint NOT NULL DEFAULT (abs(-9)));
 CREATE TABLE restock_rules(id INTEGER PRIMARY KEY, units bigint DEFAULT (abs(-7)),
   enabled boolean NOT NULL DEFAULT TRUE, lock_version bigint NOT NULL DEFAULT 0);
 CREATE TABLE tallies(tenant TEXT COLLATE NOCASE NOT NULL, slot INTEGER NOT NULL, likes INTEGER, replies INTEGER, lock_version INTEGER NOT NULL DEFAULT 0, counted_at DATETIME, PRIMARY KEY(tenant,slot));
 INSERT INTO tallies(tenant,slot) VALUES('a',1),('a',2),('b',1);
 CREATE TABLE tally_events(id INTEGER PRIMARY KEY NOT NULL, tenant TEXT, slot INTEGER, kind TEXT NOT NULL, parent_id INTEGER REFERENCES tally_events(id), children INTEGER, FOREIGN KEY(tenant,slot) REFERENCES tallies(tenant,slot));
 INSERT INTO tally_events(id,tenant,slot,kind,parent_id) VALUES(1,'A',1,'post',NULL),(2,'A',1,'reply',1),(3,'A',1,'reply',1),(4,'b',1,'reply',NULL),(5,NULL,1,'reply',NULL);
 CREATE TABLE readings(id INTEGER PRIMARY KEY, person_id INTEGER REFERENCES people,
   created_at datetime(6) NOT NULL, updated_at datetime(6) NOT NULL, seen_at datetime(3));
 CREATE TABLE appointments(starts_at DATETIME NOT NULL, ends_at TIMESTAMP(6) NOT NULL,
   label TEXT NOT NULL, updated_at DATETIME NOT NULL, lock_version INTEGER NOT NULL DEFAULT 0,
   PRIMARY KEY(starts_at,ends_at));
 CREATE TABLE labels(code TEXT PRIMARY KEY, name TEXT, payload);
 CREATE TABLE samples(id INTEGER PRIMARY KEY, code ANY DEFAULT '007', raw DEFAULT '007',
   units NUMERIC DEFAULT ' 3.0e+5 ', price DECIMAL(10,2) DEFAULT 2.75,
   caption ANY DEFAULT 'O''Connor', present ANY DEFAULT TRUE, data DEFAULT X'01FF',
   empty ANY DEFAULT X'', whole DEFAULT 2.0, negative NUMERIC DEFAULT -9223372036854775808);
 CREATE TABLE strict_samples(id INTEGER PRIMARY KEY, code ANY DEFAULT '007',
   whole ANY DEFAULT 2.0, enabled ANY DEFAULT FALSE, data ANY DEFAULT X'01FF') STRICT;
 INSERT INTO labels(code) VALUES ('a'),('b'),(NULL),(NULL);
 CREATE TABLE holidays(day DATE NOT NULL PRIMARY KEY, name TEXT NOT NULL);
 CREATE TABLE visits(id bigint NOT NULL PRIMARY KEY, name TEXT NOT NULL, created_on DATE NOT NULL, updated_on DATE NOT NULL DEFAULT '2001-01-01', updated_at DATETIME(6) NOT NULL, seen_at TIMESTAMP(3), lock_version bigint NOT NULL DEFAULT 0);
 CREATE TABLE titles(id INTEGER PRIMARY KEY, tenant INTEGER NOT NULL DEFAULT NULL, title TEXT NOT NULL, state TEXT NOT NULL, note TEXT NOT NULL,
   folded text GENERATED ALWAYS AS (lower(title)) VIRTUAL NOT NULL,
   published_on DATE DEFAULT '2024-02-29', review_at DATETIME(6) DEFAULT '2001-01-01 00:00:01.123456+05:45',
   computed_at DATETIME(6) DEFAULT CURRENT_TIMESTAMP, created_at DATETIME(6) DEFAULT ((null)), updated_on DATE DEFAULT NULL, updated_at DATETIME NOT NULL DEFAULT '2000-01-01 00:00:00+00:00');
 CREATE UNIQUE INDEX "catalog (folded)" ON titles /* (quoted) */ (tenant, lower(replace(title, '),', '),')) COLLATE NOCASE DESC) WHERE state='live' AND title <> 'x,) --';
 CREATE INDEX catalog_nonunique ON titles(title);
 CREATE TABLE accounts(id TEXT PRIMARY KEY NOT NULL);
 CREATE TABLE invoices(id INTEGER PRIMARY KEY, account_id INTEGER REFERENCES accounts);
 INSERT INTO accounts VALUES('1'),('01');
 INSERT INTO invoices VALUES(1,1);
 CREATE TABLE users(id TEXT COLLATE BINARY PRIMARY KEY NOT NULL);
 CREATE TABLE rooms(id TEXT COLLATE NOCASE PRIMARY KEY NOT NULL);
 CREATE TABLE memberships(user_id TEXT COLLATE NOCASE NOT NULL REFERENCES users,room_id TEXT NOT NULL REFERENCES rooms,PRIMARY KEY(user_id,room_id));
 INSERT INTO users VALUES('a'),('A');
 INSERT INTO rooms VALUES('Room');
 CREATE TABLE subscriptions(id INTEGER PRIMARY KEY, room_id TEXT UNIQUE REFERENCES rooms);
 INSERT INTO subscriptions VALUES(1,'ROOM'),(2,'room');
 INSERT INTO memberships VALUES('a','room');
 CREATE TABLE spellings(id INTEGER PRIMARY KEY, term TEXT COLLATE NOCASE NOT NULL, slug TEXT NOT NULL);
 CREATE UNIQUE INDEX spelling_binary ON spellings(term COLLATE BINARY);
 CREATE UNIQUE INDEX partial_slug ON spellings(slug) WHERE id>0;
 INSERT INTO spellings VALUES(1,'a','same'),(2,'A','other'),(3,X'61','third');
 CREATE TABLE people(id INTEGER PRIMARY KEY, manager_id INTEGER REFERENCES people);
 CREATE TABLE profiles(id INTEGER PRIMARY KEY,person_id INTEGER UNIQUE REFERENCES PEOPLE(ID));
 CREATE TABLE posts(id INTEGER PRIMARY KEY,author_id INTEGER REFERENCES people,editor_id INTEGER REFERENCES people);
 CREATE UNIQUE INDEX edited ON posts(editor_id) WHERE author_id IS NOT NULL;
 CREATE TABLE assets(region TEXT, digest BLOB,PRIMARY KEY(region,digest)) WITHOUT ROWID;
 CREATE TABLE attachments(id INTEGER PRIMARY KEY,region TEXT,digest BLOB, FOREIGN KEY(region,digest) REFERENCES assets);
 INSERT INTO people VALUES(1,NULL),(2,1);
 INSERT INTO profiles VALUES(42,1);
 CREATE TABLE aliases(id INTEGER PRIMARY KEY, person_id TEXT UNIQUE REFERENCES people);
 INSERT INTO aliases VALUES(1,'01'),(2,'1');
 INSERT INTO posts VALUES(10,1,2),(11,NULL,2);
 INSERT INTO assets VALUES('a',X'0031'),('b',X'0032');
 INSERT INTO attachments VALUES(1,'a',X'0031'),(2,'a',NULL),(3,'a',X'0031');`)
	if err != nil {
		t.Fatal(err)
	}
	tables, err := sqlite.Inspect(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	if _, sourceErr := recordgen.PostgreSQL.Source("models", tables); sourceErr == nil {
		t.Fatal("accepted SQLite catalog as PostgreSQL")
	}
	pathConfig := recordgen.Through{Owner: "users", Via: "Memberships", Source: "Room", Writable: true}
	if _, sourceErr := recordgen.SQLite.Source("models", tables, pathConfig); sourceErr == nil {
		t.Fatal("BINARY room key permits multiple spellings of the same NOCASE room")
	}
	if _, execErr := db.ExecContext(t.Context(), "CREATE UNIQUE INDEX endpoints ON memberships(room_id COLLATE NOCASE,user_id COLLATE BINARY)"); execErr != nil {
		t.Fatal(execErr)
	}
	tables, err = sqlite.Inspect(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	source, err := recordgen.SQLite.Source("models", tables, recordgen.Through{Owner: "tallies", Via: "TallyEvents", Source: "Parent"}, pathConfig)
	if err != nil {
		t.Fatal(err)
	}
	src, test := filepath.Join(dir, "records.gen.go"), filepath.Join(dir, "association_test.go")
	if writeFileErr := os.WriteFile(src, source, 0600); writeFileErr != nil {
		t.Fatal(writeFileErr)
	}
	cases, err := os.ReadFile("testdata/sqlite_test.go")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(test, cases, 0600); err != nil {
		t.Fatal(err)
	}
	copyModelTest(t, filepath.Join(dir, "index_test.go"))
	copyModelTest(t, filepath.Join(dir, "rules_test.go"))
	copyModelTest(t, filepath.Join(dir, "preload_revision_test.go"))
	runGeneratedTest(t, "grail.test/sqliteassoc", dir, "TEST_SQLITE_PATH="+path)
}
