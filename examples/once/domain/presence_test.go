package domain

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

func presenceDB(t *testing.T) (*sql.DB, string) {
	t.Helper()
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	token, err := SetUp(t.Context(), db, Registration{Name: "Ada", Email: "ada@example.org", Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO users(name,email_address,password_digest) VALUES('Grace','g@example.org','g');
 INSERT INTO memberships(room_id,user_id) VALUES(1,2)`); err != nil {
		t.Fatal(err)
	}
	return db, token
}

func TestUnreadTransitions(t *testing.T) {
	ctx := t.Context()
	db, token := presenceDB(t)
	visit, err := Enter(ctx, db, token, 1)
	if err != nil {
		t.Fatal(err)
	}
	var until int64
	if err := db.QueryRow("SELECT present_until FROM visits WHERE id=?", visit.ID).Scan(&until); err != nil {
		t.Fatal(err)
	}
	log := cable.SQLite{DB: db}
	head := func() int64 {
		t.Helper()
		n, err := log.Head(ctx, DirectoryTopic(1))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	run := testcases.Expect(t, 2*4*2*2*3)
	for _, kind := range []string{Open, Direct} {
		for _, mode := range []string{"invisible", "nothing", "mentions", "everything"} {
			for _, sender := range []int64{1, 2} {
				for _, behind := range []bool{false, true} {
					for _, offset := range []int64{-1, 0, 1} {
						run(fmt.Sprintf("%s/%s/%d/%t/%d", kind, mode, sender, behind, offset), func(t *testing.T) {
							if _, err := db.Exec("UPDATE rooms SET type=?", kind); err != nil {
								t.Fatal(err)
							}
							if _, err := db.Exec("UPDATE memberships SET unread_at=CASE WHEN ? THEN 7 END, involvement=? WHERE user_id=1", behind, mode); err != nil {
								t.Fatal(err)
							}
							before := head()
							m := Message{CreatorID: sender, RoomID: 1, CreatedAt: until + offset}
							if err := sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error { return m.markUnread(ctx, tx) }); err != nil {
								t.Fatal(err)
							}
							want := sql.NullInt64{Valid: behind}
							if behind {
								want.Int64 = 7
							}
							if sender == 2 && offset > 0 && mode != "invisible" && (!behind || kind == Direct) {
								want = sql.NullInt64{Int64: m.CreatedAt, Valid: true}
								before++
							}
							var got sql.NullInt64
							if err := db.QueryRow("SELECT unread_at FROM memberships WHERE user_id=1").Scan(&got); err != nil {
								t.Fatal(err)
							}
							if got != want || head() != before {
								t.Fatalf("unread %v, head %d, want %v and %d", got, head(), want, before)
							}
						})
					}
				}
			}
		}
	}
}

func TestPresence(t *testing.T) {
	ctx := t.Context()
	db, token := presenceDB(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	enter := func() Visit { t.Helper(); v, err := Enter(ctx, db, token, 1); check(err); return v }
	unread := func(want bool) {
		t.Helper()
		m, err := Memberships.Find(ctx, db, 1, 1)
		check(err)
		if (m.UnreadAt != nil) != want {
			t.Fatalf("unread %v, want %t", m.UnreadAt, want)
		}
	}
	post := func() {
		t.Helper()
		_, err := Publish(ctx, db, 1, 2, "hello", "", func(Post) ([]byte, error) { return []byte("hello"), nil })
		check(err)
	}
	first, second := enter(), enter()
	check(first.Absent(ctx, db))
	check(first.Leave(ctx, db))
	post()
	unread(false)
	check(second.Absent(ctx, db))
	fault := errors.New("render failed")
	log := cable.SQLite{DB: db}
	before, err := log.Head(ctx, DirectoryTopic(1))
	check(err)
	_, err = Publish(ctx, db, 1, 2, "fail", "", func(Post) ([]byte, error) { return nil, fault })
	if !errors.Is(err, fault) {
		t.Fatal(err)
	}
	unread(false)
	after, err := log.Head(ctx, DirectoryTopic(1))
	check(err)
	if before != after {
		t.Fatal("broadcast survived rollback")
	}
	post()
	unread(true)
	check(second.Present(ctx, db))
	unread(false)
	_, err = db.Exec("UPDATE visits SET present_until=0")
	check(err)
	post()
	unread(true)
	check(second.Refresh(ctx, db))
	unread(true)
	check(second.Present(ctx, db))
	unread(false)
	_, err = db.Exec("DELETE FROM memberships WHERE user_id=1; INSERT INTO memberships(room_id,user_id) VALUES(1,1)")
	check(err)
	for _, renew := range []func(context.Context, *sql.DB) error{second.Present, second.Refresh} {
		if err := renew(ctx, db); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal("revived an old subscription", err)
		}
	}
	check(second.Leave(ctx, db))
	third := enter()
	_, err = db.Exec("UPDATE sessions SET expires_at=?", time.Now().Unix()-1)
	check(err)
	if err := third.Refresh(ctx, db); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("refreshed expired session", err)
	}
	post()
	unread(true)
	_, err = db.Exec("DELETE FROM sessions")
	check(err)
	if ok, err := Visits.Exists(ctx, db); err != nil || ok {
		t.Fatal("visit survived logout", ok, err)
	}
}
