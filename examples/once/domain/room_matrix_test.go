package domain_test

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/testdb"
)

// User 1 is the administrator, 2 created the room and 3 is an ordinary
// member. Bits 0..2 represent membership independently of the SQL queries.
// Include missing creators, stale open memberships and administrators
// outside the room. Target 0 means open to everyone.
func TestRoomMatrix(t *testing.T) {
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	if _, err := domain.SetUp(t.Context(), db, domain.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO users(name,email_address,password_digest) VALUES('B','b@example.com','b'),('C','c@example.com','c')"); err != nil {
		t.Fatal(err)
	}
	run := testcases.Expect(t, 3*7*3*8)
	for _, kind := range []string{domain.Open, domain.Closed, domain.Direct} {
		for start := 1; start <= 7; start++ {
			for actor := 1; actor <= 3; actor++ {
				for target := 0; target <= 7; target++ {
					run(fmt.Sprintf("%s/%03b/user%d/%03b", kind, start, actor, target), func(t *testing.T) {
						checkRoomChange(t, db, kind, start, actor, target)
					})
				}
			}
		}
	}
}

func checkRoomChange(t *testing.T, db *sql.DB, kind string, start, actor, target int) {
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE rooms SET type=?,creator_id=2 WHERE id=1", kind)
	exec("DELETE FROM memberships")
	change := domain.RoomChange{Name: "new", Type: domain.Closed}
	if target == 0 {
		change.Type = domain.Open
	}
	for i := 1; i <= 3; i++ {
		bit := 1 << (i - 1)
		if start&bit != 0 {
			exec("INSERT INTO memberships(room_id,user_id) VALUES(1,?)", i)
		}
		if target&bit != 0 {
			change.Users = append(change.Users, int64(i))
		}
	}

	var wantErr error
	wantType, want := kind, start
	switch {
	case kind == domain.Direct || start&(1<<(actor-1)) == 0:
		wantErr = sql.ErrNoRows
	case actor == 3:
		wantErr = domain.ErrForbidden
	case target == 0:
		wantType, want = domain.Open, 7
	default:
		wantType, want = domain.Closed, target
	}
	_, err := change.Save(t.Context(), db, int64(actor), 1)
	var got int
	var gotType string
	if e := db.QueryRow(`SELECT r.type,coalesce(sum(1<<(user_id-1)),0)
 FROM rooms r LEFT JOIN memberships m ON r.id=m.room_id WHERE r.id=1 GROUP BY r.id`).Scan(&gotType, &got); e != nil {
		t.Fatal(e)
	}
	if !errors.Is(err, wantErr) || got != want || gotType != wantType {
		t.Fatalf("got %03b %s %v, want %03b %s %v", got, gotType, err, want, wantType, wantErr)
	}
}
