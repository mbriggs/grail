package boot

import (
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/db"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record/sqlite"
)

const roomSeed = `
 INSERT INTO users(name,email_address,password_digest) VALUES('Ada','ada@example.org','secret');
 INSERT INTO rooms(name,type,creator_id) VALUES('First','Rooms::Open',1),('Other','Rooms::Open',1);
 INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'a','a',1),(2,1,'b','b',2);`

func checkCounts(t *testing.T, db *sql.DB) {
	t.Helper()
	var bad, triggers int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM rooms WHERE messages_count<>(SELECT count(*) FROM messages WHERE room_id=rooms.id)`).Scan(&bad); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM sqlite_schema WHERE type='trigger' AND name IN ('count_message','move_message','uncount_message')`).Scan(&triggers); err != nil {
		t.Fatal(err)
	}
	if bad != 0 || triggers != 3 {
		t.Fatalf("%d wrong room counts, %d/3 triggers", bad, triggers)
	}
}

func TestEmbeddedMigrationsAtBoot(t *testing.T) {
	t.Chdir(t.TempDir())
	const file = "empty ?#.sqlite3"
	t.Setenv("GRAIL_SQLITE_PATH", file)
	if err := os.MkdirAll("db/migrate", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	db, err := Database(t.Context())
	if db != nil {
		testcases.Close(t, db)
	}
	if !errors.Is(err, migrate.ErrPending) {
		t.Fatalf("empty checkout hid embedded migrations: %v", err)
	}
}

func TestCountRecovery(t *testing.T) {
	t.Chdir("../..")
	path := filepath.Join(t.TempDir(), "chat.db")
	t.Setenv("GRAIL_SQLITE_PATH", path)
	ctx := t.Context()
	runner := migrate.Runner{SQLitePath: path, Sources: []fs.FS{database.Migrations}}
	if err := runner.Load(ctx, "db/schema.sql"); err != nil {
		t.Fatal(err)
	}
	if err := runner.Seed(ctx, roomSeed); err != nil {
		t.Fatal(err)
	}
	// Check the seed through an independent connection before boot can
	// repair a broken snapshot.
	pool, err := sqlite.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, pool)
	db := pool.SQLitePool()
	checkCounts(t, db)
	if _, execErr := db.ExecContext(t.Context(), `DROP TRIGGER count_message;
 INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'c','c',3)`); execErr != nil {
		t.Fatal(execErr)
	}
	t.Chdir(t.TempDir())
	if mkdirAllErr := os.MkdirAll("db/migrate", 0700); mkdirAllErr != nil {
		t.Fatal(mkdirAllErr)
	}
	if _, createErr := migrate.Create("db/migrate", "pending_at_boot", "SELECT 1;", "SELECT 1;"); createErr != nil {
		t.Fatal(createErr)
	}
	// A migration in an unrelated working directory must not affect boot.
	other, err := Database(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, other)
	checkCounts(t, other.SQLitePool())
	if _, err := db.ExecContext(t.Context(), "UPDATE messages SET room_id=2 WHERE id=1; DELETE FROM messages WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	checkCounts(t, other.SQLitePool())
}

func TestCountRepairTransaction(t *testing.T) {
	ctx := t.Context()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	exec := func(stmt string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	exec(roomSeed)
	// No write lock or recount when all three definitions are intact.
	exec("PRAGMA query_only=ON")
	if err := database.EnsureMessageCounts(ctx, records); err != nil {
		t.Fatal(err)
	}
	exec("PRAGMA query_only=OFF")
	// A replacement trigger with the expected name can still lose writes.
	exec(`DROP TRIGGER count_message;
 CREATE TRIGGER count_message AFTER INSERT ON messages BEGIN SELECT 1; END;
 INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'c','c',3);
 CREATE TRIGGER reject_recount BEFORE UPDATE OF messages_count ON rooms BEGIN SELECT raise(ABORT,'injected'); END;`)
	if err := database.EnsureMessageCounts(ctx, records); err == nil {
		t.Fatal("missed injected recount failure")
	}
	var retained int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM sqlite_schema WHERE type='trigger' AND name IN ('count_message','move_message','uncount_message')").Scan(&retained); err != nil || retained != 3 {
		t.Fatal("partially dropped triggers", retained, err)
	}
	exec(`DROP TRIGGER reject_recount;
 CREATE TABLE recounts(room INTEGER PRIMARY KEY);
 CREATE TRIGGER tally AFTER UPDATE OF messages_count ON rooms WHEN NEW.id=2 BEGIN INSERT INTO recounts VALUES(NEW.id); END;`)
	// Room two is untouched by the writer. A second recount would violate
	// the tally key even if both workers first read a damaged catalog.
	db.SetMaxOpenConns(3)
	start := make(chan struct{})
	done := make(chan error, 3)
	for range 2 {
		go func() {
			<-start
			done <- database.EnsureMessageCounts(ctx, records)
		}()
	}
	go func() {
		<-start
		_, err := db.ExecContext(ctx, `INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'d','d',4)`)
		done <- err
	}()
	close(start)
	for range 3 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	checkCounts(t, db)
	exec("INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'e','e',5)")
	checkCounts(t, db)
}

func TestSQLiteEnvironmentAtBoot(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("db", 0700); err != nil {
		t.Fatal(err)
	}
	for _, env := range []string{"development", "test", "production"} {
		path := "db/" + env + ".sqlite3"
		runner := migrate.Runner{SQLitePath: path, Environment: env, Sources: []fs.FS{database.Migrations}}
		if err := runner.Migrate(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ env, override, want string }{
		{"", "", "development"},
		{"test", "", "test"},
		{"production", "", "production"},
		{"production", "db/production.sqlite3", "production"},
	} {
		t.Setenv("GRAIL_ENV", tc.env)
		t.Setenv("GRAIL_SQLITE_PATH", tc.override)
		db, err := Database(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		var file string
		err = db.SQLitePool().QueryRowContext(t.Context(), "SELECT file FROM pragma_database_list WHERE name='main'").Scan(&file)
		testcases.Close(t, db)
		if err != nil || filepath.Base(file) != tc.want+".sqlite3" {
			t.Errorf("env %q path %q opened %q, want %s.sqlite3: %v", tc.env, tc.override, file, tc.want, err)
		}
	}
	t.Setenv("GRAIL_ENV", "")
	t.Setenv("GRAIL_SQLITE_PATH", "db/production.sqlite3")
	if _, err := Database(t.Context()); err == nil || !strings.Contains(err.Error(), `environment "production"`) {
		t.Error("development opened production's database:", err)
	}
}
