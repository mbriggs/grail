package web_test

import (
	"encoding/json/v2"
	"errors"
	"testing"
	"time"

	"example.com/shop/domain"
	"example.com/shop/internal/testapp"
	adapter "github.com/mbriggs/grail/record/pg"
	"golang.org/x/crypto/bcrypt"
)

func TestEmailIdentity(t *testing.T) {
	ctx := t.Context()
	pool := testapp.Database(t)
	db := adapter.Wrap(pool)
	// query pending jobs
	users := domain.Users
	hash, err := bcrypt.GenerateFromPassword([]byte("phrase"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	_, err = users.Create(ctx, db, users.EmailAddress.Set("a\ufffd@example.org"), users.PasswordDigest.Set(string(hash)))
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"A\xff@example.org", "A\x00@example.org"} {
		if _, err := domain.NormalizeEmail(bad); err == nil {
			t.Fatal("accepted malformed address")
		}
		if _, err := domain.SignIn(ctx, db, bad, "phrase", ""); !errors.Is(err, domain.ErrUnauthorized) {
			t.Fatal("invalid bytes matched a valid account", err)
		}
		if err := domain.RequestReset(ctx, db, bad); err != nil {
			t.Fatal(err)
		}
	}
	// The time to refuse someone mustn't tell which accounts exist. A real check takes far longer.
	for address, digest := range map[string]string{"none@example.org": "", "locked@example.org": "!"} {
		if _, err := users.Create(ctx, db, users.EmailAddress.Set(address), users.PasswordDigest.Set(digest)); err != nil {
			t.Fatal(err)
		}
	}
	for _, address := range []string{"nobody@example.org", "none@example.org", "locked@example.org"} {
		start := time.Now()
		if _, err := domain.SignIn(ctx, db, address, "phrase", ""); !errors.Is(err, domain.ErrUnauthorized) || time.Since(start) < 30*time.Millisecond {
			t.Error(address, "was refused after", time.Since(start), err)
		}
	}
	var n int
	if err := query(ctx, "SELECT count(*) FROM "+pending).Scan(&n); err != nil || n != 0 {
		t.Fatal("unexpected reset jobs", n, err)
	}

	normalize := func(raw string) string {
		t.Helper()
		v, err := domain.NormalizeEmail(raw)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	create := func(value string) domain.User {
		t.Helper()
		u, err := users.Create(ctx, db, users.EmailAddress.Set(value), users.PasswordDigest.Set(string(hash)))
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	const raw = "\tAda@Example.ORG "
	addr := normalize(raw)
	if normalize(addr) != addr {
		t.Fatal("non-idempotent normalization")
	}
	u := create(addr)
	found, err := users.Where(users.EmailAddress.Eq(normalize(raw))).Sole(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	var exact bool
	if err := query(ctx, "SELECT EXISTS(SELECT 1 FROM users WHERE email_address=$1)", raw).Scan(&exact); err != nil {
		t.Fatal(err)
	}
	changed, err := users.Update(ctx, db, u.ID, users.EmailAddress.Set(normalize(" Ada+Edit@Example.ORG ")))
	if err != nil {
		t.Fatal(err)
	}
	old := create("Legacy@Example.ORG")
	loaded, err := users.Find(ctx, db, old.ID)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := users.Where(users.EmailAddress.Eq(normalize(old.EmailAddress))).Exists(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	trace, err := json.Marshal([]any{u.EmailAddress, found.ID == u.ID, exact, changed.EmailAddress, loaded.EmailAddress, legacy})
	if err != nil {
		t.Fatal(err)
	}
	t.Log("email identity", string(trace))

	// Two independent writers compete for one normalized address.
	other := create("other@example.org")
	// acquire writers
	start := make(chan struct{})
	results := make(chan error, 2)
	first, second := normalize(" New@Example.ORG "), normalize("NEW@example.org")
	go func() {
		<-start
		_, err := users.Update(ctx, adapter.Wrap(a), u.ID, users.EmailAddress.Set(first))
		results <- err
	}()
	go func() {
		<-start
		_, err := users.Update(ctx, adapter.Wrap(b), other.ID, users.EmailAddress.Set(second))
		results <- err
	}()
	close(start)
	win, lose := <-results, <-results
	if win != nil {
		win, lose = lose, win
	}
	var pg interface{ SQLState() string }
	var lite interface{ Code() int }
	if win != nil || !(errors.As(lose, &pg) && pg.SQLState() == "23505" || errors.As(lose, &lite) && lite.Code() == 2067) {
		t.Fatal("expected exactly one unique conflict", win, lose)
	}
	winner, err := users.Where(users.EmailAddress.Eq("new@example.org")).Sole(ctx, adapter.Wrap(a))
	if err != nil || winner.ID != u.ID && winner.ID != other.ID {
		t.Fatal("lost winner", err)
	}
	loser := changed
	if winner.ID == u.ID {
		loser = other
	}
	unchanged, err := users.Find(ctx, adapter.Wrap(b), loser.ID)
	if err != nil || unchanged.EmailAddress != loser.EmailAddress {
		t.Fatal("conflicting update changed the other account", err)
	}
}
