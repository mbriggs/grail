package chat

import (
	"database/sql"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/db"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

var (
	lobbyDB  = testdb.SQLiteFixture(seedLobby, database.Migrations)
	importDB = testdb.SQLiteFixture(func(t testing.TB, db *sql.DB) string {
		return setUpAccount(t, db, "Jason", "jason@37signals.com")
	}, database.Migrations)
)

func seedLobby(t testing.TB, db *sql.DB) string {
	return setUpAccount(t, db, "Ada", "ada@example.org")
}

func setUpAccount(t testing.TB, db *sql.DB, name, email string) string {
	t.Helper()
	token, err := accounts.SetUp(t.Context(), sqlite.Wrap(db), accounts.Registration{Name: name, Email: email, Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func presenceDB(t *testing.T) (*sql.DB, string) {
	t.Helper()
	db, token := lobbyDB(t)
	addGrace(t, db)
	return db, token
}

// Issue the session inside the virtual clock so its expiry follows test time.
func freshPresenceDB(t *testing.T) (*sql.DB, string) {
	t.Helper()
	db := testapp.Database(t)
	token := seedLobby(t, db)
	addGrace(t, db)
	return db, token
}

func addGrace(t testing.TB, db *sql.DB) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), `INSERT INTO users(name,email_address,password_digest) VALUES('Grace','g@example.org','g');
 INSERT INTO memberships(room_id,user_id) VALUES(1,2)`); err != nil {
		t.Fatal(err)
	}
}

func renderRemoval(int64) ([]byte, error) { return []byte("remove"), nil }
