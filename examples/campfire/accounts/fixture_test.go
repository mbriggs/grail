package accounts

import (
	"database/sql"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/db"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

var signedInDB = testdb.SQLiteFixture(seedPresence, database.Migrations)

// presenceDB copies one prepared account, so only the first caller hashes
// the password.
func presenceDB(t *testing.T) (*sql.DB, string) {
	t.Helper()
	return signedInDB(t)
}

// Issue the session inside the virtual clock so its expiry follows test time.
func freshPresenceDB(t *testing.T) (*sql.DB, string) {
	t.Helper()
	db := testapp.Database(t)
	return db, seedPresence(t, db)
}

func seedPresence(t testing.TB, db *sql.DB) string {
	t.Helper()
	token, err := SetUp(t.Context(), sqlite.Wrap(db), Registration{Name: "Ada", Email: "ada@example.org", Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO users(name,email_address,password_digest) VALUES('Grace','g@example.org','g');
 INSERT INTO memberships(room_id,user_id) VALUES(1,2)`); err != nil {
		t.Fatal(err)
	}
	return token
}
