package accounts

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/signed"
)

func TestResetExpiry(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)))
		db, old := freshPresenceDB(t)
		records := sqlite.Wrap(db)
		store := events.Store{DB: records}
		ctx := t.Context()
		links, err := NewMailLinks(strings.Repeat("ab", 32))
		if err != nil {
			t.Fatal(err)
		}
		user, err := Users.Find(ctx, records, 1)
		if err != nil {
			t.Fatal(err)
		}
		token, err := links.resets.EncryptURL(resetFor(user), time.Now().Add(resetLifetime))
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(15*time.Minute - time.Millisecond)
		if email, resetEmailErr := links.ResetEmail(ctx, records, token); resetEmailErr != nil || email == "" {
			t.Fatal(email, resetEmailErr)
		}
		// A valid lookup can finish just before the deadline. Hold the
		// only connection until the replacement is queued and time runs out.
		db.SetMaxOpenConns(1)
		conn, err := db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		waits := db.Stats().WaitCount
		// The synctest clock advances only when the caller blocks.
		time.AfterFunc(time.Millisecond, func() {
			if err := conn.Close(); err != nil {
				t.Error(err)
			}
		})
		session, resetErr := links.replace(ctx, store, user, token, "replacement digest")
		if db.Stats().WaitCount != waits+1 {
			t.Fatal("replacement did not wait for the connection")
		}
		if !errors.Is(resetErr, signed.ErrInvalid) || session != "" {
			t.Fatal("late replacement", resetErr)
		}
		if current, err := Users.Find(ctx, records, user.ID); err != nil || current.PasswordDigest != user.PasswordDigest {
			t.Fatal("late replacement changed the password", err)
		}
		if id, err := Resume(ctx, records, old); err != nil || id != user.ID {
			t.Fatal("late replacement revoked the original session", err)
		}
		if _, err := links.ResetEmail(ctx, records, token); !errors.Is(err, signed.ErrInvalid) {
			t.Fatal("expired username", err)
		}
		if got, err := links.Reset(ctx, store, token, "new password"); !errors.Is(err, signed.ErrInvalid) || got != "" {
			t.Fatal("expired link created a session", err)
		}
	})
}

func TestRegistrationPassword(t *testing.T) {
	t.Parallel()
	for _, invalid := range []Registration{
		{Name: "  ", Email: "ada@example.org", Password: "secret"},
		{Name: "Ada", Email: "  ", Password: "secret"},
		{Name: "Ada", Email: "ada\x00@example.org", Password: "secret"},
	} {
		if _, _, err := invalid.credentials(); !errors.Is(err, ErrRegistration) {
			t.Fatalf("expected registration error, got %v", err)
		}
	}
	input := Registration{Name: "Ada", Email: "ada@example.org"}
	for _, password := range []string{"", " \t\u3000", strings.Repeat("x", 73), strings.Repeat("茶", 25)} {
		input.Password = password
		if _, _, err := input.credentials(); !errors.Is(err, ErrRegistration) {
			t.Errorf("registration accepted invalid %d-byte password: %v", len(password), err)
		}
	}
	input.Password = strings.Repeat("茶", 24)
	if _, _, err := input.credentials(); err != nil {
		t.Fatal(err)
	}
}

func TestResetRace(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, old := presenceDB(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	db.SetMaxOpenConns(2)
	links, err := NewMailLinks(strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	user, err := Users.Find(ctx, records, 1)
	if err != nil {
		t.Fatal(err)
	}
	token, err := links.resets.EncryptURL(resetFor(user), time.Now().Add(resetLifetime))
	if err != nil {
		t.Fatal(err)
	}

	// Both requests reach the write with a valid lookup and a new digest.
	// Release them together, independent of bcrypt timing or lock ordering.
	type attempt struct {
		err      error
		owner    User
		password string
		session  string
		hash     []byte
	}
	attempts := []attempt{{password: "first password"}, {password: "second password"}}
	for i := range attempts {
		a := &attempts[i]
		a.owner, err = links.owner(ctx, records, token)
		if err != nil {
			t.Fatal(err)
		}
		a.hash, err = passwordDigest(a.password)
		if err != nil {
			t.Fatal(err)
		}
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range attempts {
		a := &attempts[i]
		wg.Go(func() {
			<-start
			a.session, a.err = links.replace(ctx, store, a.owner, token, string(a.hash))
		})
	}
	close(start)
	wg.Wait()
	var winner *attempt
	for i := range attempts {
		a := &attempts[i]
		if errors.Is(a.err, signed.ErrInvalid) && a.session == "" {
			continue
		}
		if a.err != nil || a.session == "" {
			t.Fatal("unexpected reset result", a.err)
		}
		if winner != nil {
			t.Fatal("both resets committed")
		}
		winner = a
	}
	if winner == nil {
		t.Fatal("neither reset committed")
	}
	if id, err := Resume(ctx, records, winner.session); err != nil || id != user.ID {
		t.Fatal(id, err)
	}
	if _, err := SignIn(ctx, records, user.Email(), winner.password, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := Resume(ctx, records, old); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("old session survived", err)
	}
	if _, err := links.Reset(ctx, store, token, "third password"); !errors.Is(err, signed.ErrInvalid) {
		t.Fatal("replayed reset", err)
	}
}

func TestFirstName(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{"Ada Lovelace": "Ada", "Grace": "Grace", "  Ada  Byron Lovelace ": "Ada", "": ""} {
		if got := FirstName(name); got != want {
			t.Errorf("FirstName(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestCredentialCommit(t *testing.T) {
	ctx := t.Context()
	db, token := presenceDB(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO push_subscriptions(user_id,endpoint,p256dh_key,auth_key,user_agent,created_at,updated_at)
 VALUES(1,'https://push.example.org/1','key','auth','agent',1,1),
 (2,'https://push.example.org/2','key','auth','agent',1,1)`); err != nil {
		t.Fatal(err)
	}
	remote, err := RemoteUser(1).Subscribe(ctx, &cable.Listener{Source: cable.Log{DB: records}})
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Close()
	name := "Ada Lovelace"
	if _, updateProfileErr := UpdateProfile(ctx, store, 1, token, ProfileEdit{Name: &name}); updateProfileErr != nil {
		t.Fatal(updateProfileErr)
	}
	user, err := Users.Find(ctx, records, 1)
	if err != nil || user.Name != name {
		t.Fatal(user.Name, err)
	}
	cancelled := errors.New("cancelled change")
	change := func(outcome error) error {
		return records.Transaction(ctx, func(tx record.Tx) error {
			if err := changePassword(ctx, store, tx, user, "replacement"); err != nil {
				return err
			}
			if _, err := Users.Where(Users.ID.Eq(1)).UpdateAll(ctx, tx, Users.Name.Set("Ada")); err != nil {
				return err
			}
			return outcome
		})
	}
	if err := change(cancelled); !errors.Is(err, cancelled) {
		t.Fatal(err)
	}
	if _, err := Resume(ctx, records, token); err != nil {
		t.Fatal("rollback lost session", err)
	}
	if n, err := PushSubscriptions.Count(ctx, records); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	var sent int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM grail_cable_messages").Scan(&sent); err != nil || sent != 0 {
		t.Fatal("premature disconnect", sent, err)
	}
	if err := change(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := Resume(ctx, records, token); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("old session survived", err)
	}
	if sub, err := PushSubscriptions.Sole(ctx, records); err != nil || sub.UserID != 2 {
		t.Fatal("wrong subscription retained", err)
	}
	wait, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if msg, err := remote.Next(wait); err != nil || msg.Position != 1 || string(msg.Payload) != `{"type":"disconnect","reconnect":true}` {
		t.Fatal(msg, err)
	}
}
