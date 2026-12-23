package accounts_test

import (
	"database/sql"
	"sync"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/record/sqlite"
)

func checkSetup(t *testing.T, db *sql.DB, want int) {
	t.Helper()
	for _, table := range []string{"accounts", "invitations", "mention_keys", "users", "rooms", "memberships", "sessions", "avatars"} {
		var got int
		if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM "+table).Scan(&got); err != nil || got != want {
			t.Fatalf("%s: %d, want %d, error %v", table, got, want, err)
		}
	}
}

func TestSetupRace(t *testing.T) {
	t.Parallel()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	db.SetMaxOpenConns(5)
	start := make(chan struct{})
	var wg sync.WaitGroup
	names := [...]string{"A", "B", "C", "D", "E"}
	var tokens [len(names)]string
	for i, name := range names {
		wg.Go(func() {
			<-start
			token, err := accounts.SetUp(t.Context(), records, accounts.Registration{Name: name, Email: name + "@example.org", Password: "secret123456", Avatar: []byte(name)})
			if err != nil {
				t.Error(err)
			}
			tokens[i] = token
		})
	}
	close(start)
	wg.Wait()
	checkSetup(t, db, 1)
	winners := 0
	for i, token := range tokens {
		if token == "" {
			continue
		}
		winners++
		id, err := accounts.Resume(t.Context(), records, token)
		if err != nil {
			t.Fatal(err)
		}
		user, err := accounts.Users.Find(t.Context(), records, id)
		if err != nil || user.Name != names[i] {
			t.Fatalf("wrong administrator for request %d: %v", i, err)
		}
	}
	if winners != 1 {
		t.Fatalf("%d sessions issued", winners)
	}
}

func TestSetupRollback(t *testing.T) {
	t.Parallel()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	if _, err := db.ExecContext(t.Context(), "CREATE TRIGGER fail BEFORE INSERT ON sessions BEGIN SELECT RAISE(ABORT,'session failed'); END"); err != nil {
		t.Fatal(err)
	}
	input := accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456", Avatar: []byte("avatar")}
	if token, err := accounts.SetUp(t.Context(), records, input); token != "" || err == nil {
		t.Fatal("expected failure without token")
	}
	checkSetup(t, db, 0)
	if _, err := db.ExecContext(t.Context(), "DROP TRIGGER fail"); err != nil {
		t.Fatal(err)
	}
	if token, err := accounts.SetUp(t.Context(), records, input); token == "" || err != nil {
		t.Fatal(err)
	}
	checkSetup(t, db, 1)
}
