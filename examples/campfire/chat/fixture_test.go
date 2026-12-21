package chat

import (
	"database/sql"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/record/sqlite"
)

func presenceDB(t *testing.T) (*sql.DB, string) {
	t.Helper()
	db := testapp.Database(t)
	token, err := accounts.SetUp(t.Context(), sqlite.Wrap(db), accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO users(name,email_address,password_digest) VALUES('Grace','g@example.org','g');
 INSERT INTO memberships(room_id,user_id) VALUES(1,2)`); err != nil {
		t.Fatal(err)
	}
	return db, token
}

func renderRemoval(int64) ([]byte, error) { return []byte("remove"), nil }
