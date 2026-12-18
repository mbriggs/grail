package chat

import (
	"database/sql"
	"os"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

func presenceDB(t *testing.T) (*sql.DB, string) {
	t.Helper()
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	token, err := accounts.SetUp(t.Context(), db, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO users(name,email_address,password_digest) VALUES('Grace','g@example.org','g');
 INSERT INTO memberships(room_id,user_id) VALUES(1,2)`); err != nil {
		t.Fatal(err)
	}
	return db, token
}

func renderRemoval(int64) ([]byte, error) { return []byte("remove"), nil }
