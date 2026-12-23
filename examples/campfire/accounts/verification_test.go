package accounts

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/record/sqlite"
)

func TestVerificationExpiry(t *testing.T) {
	t.Parallel()
	links, err := NewMailLinks(strings.Repeat("da", 32))
	if err != nil {
		t.Fatal(err)
	}
	v := verification{"me@example.org", "code"}
	token, err := links.invitations.EncryptURL(v, time.Now().Add(-time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if links.Address(v.Code, token) != "" {
		t.Fatal("accepted expired address")
	}
}

// A page can stay open across a policy change or rotation. Neither the
// controller's successful check nor a valid address proof authorizes a write.
func TestInvitationRecheck(t *testing.T) {
	t.Parallel()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	ctx := t.Context()
	invites, err := NewMailLinks(strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	invite, err := Invitations.Find(ctx, records, 1)
	if err != nil {
		t.Fatal(err)
	}
	page, err := JoinPage(ctx, records, invite.Code)
	if err != nil || page.VerifyEmailAddresses {
		t.Fatal(page, err)
	}
	input := Registration{Name: "Guest", Email: "guest@example.org", Password: "secret"}
	if _, execErr := db.ExecContext(t.Context(), "UPDATE accounts SET verify_email_addresses=1"); execErr != nil {
		t.Fatal(execErr)
	}
	if session, joinErr := invites.Join(ctx, records, invite.Code, "", input); !errors.Is(joinErr, ErrRegistration) || session != "" {
		t.Fatal("ignored verification requirement", joinErr)
	}
	proof, err := invites.invitations.EncryptURL(verification{input.Email, invite.Code}, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if err := RotateInvite(ctx, records, 1); err != nil {
		t.Fatal(err)
	}
	if session, err := invites.Join(ctx, records, invite.Code, proof, input); !errors.Is(err, sql.ErrNoRows) || session != "" {
		t.Fatal("accepted a retired code", err)
	}
	if n, err := Users.Count(ctx, records); err != nil || n != 2 {
		t.Fatal(n, err)
	}
}

// A verified address can have several live links. Only one request may
// commit the account, open-room grants and session.
func TestVerifiedJoinCommit(t *testing.T) {
	t.Parallel()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	db.SetMaxOpenConns(2)
	ctx := t.Context()
	links, err := NewMailLinks(strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	invite, err := Invitations.Find(ctx, records, 1)
	if err != nil {
		t.Fatal(err)
	}
	input := Registration{Name: "Bea", Email: "bea@example.org", Password: "secret", Avatar: []byte("photo")}
	var proofs [2]string
	for i := range proofs {
		proofs[i], err = links.invitations.EncryptURL(verification{input.Email, invite.Code}, time.Now().Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE accounts SET verify_email_addresses=1"); err != nil {
		t.Fatal(err)
	}
	check := func(want int) {
		t.Helper()
		var users, sessions, memberships, avatars int
		err := db.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM users), (SELECT count(*) FROM sessions),
 (SELECT count(*) FROM memberships), (SELECT count(*) FROM avatars)`).Scan(&users, &sessions, &memberships, &avatars)
		if err != nil || users != 2+want || sessions != 1+want || memberships != 2+want || avatars != want {
			t.Fatalf("after %d joins: users=%d sessions=%d memberships=%d avatars=%d err=%v", want, users, sessions, memberships, avatars, err)
		}
	}
	for _, fault := range []string{
		"BEFORE INSERT ON sessions BEGIN SELECT RAISE(ABORT,'session unavailable'); END",
		"AFTER INSERT ON users BEGIN UPDATE users SET email_address=NEW.email_address WHERE id=1; END",
	} {
		if _, err := db.ExecContext(t.Context(), "CREATE TRIGGER fail_join "+fault); err != nil {
			t.Fatal(err)
		}
		token, err := links.Join(ctx, records, invite.Code, proofs[0], input)
		if token != "" || err == nil || errors.Is(err, ErrRegistered) {
			t.Fatalf("misclassified %s: %v", fault, err)
		}
		check(0)
		if _, err := db.ExecContext(t.Context(), "DROP TRIGGER fail_join"); err != nil {
			t.Fatal(err)
		}
	}

	type result struct {
		err     error
		session string
	}
	done := make(chan result, len(proofs))
	start := make(chan struct{})
	for _, proof := range proofs {
		go func() {
			<-start
			session, err := links.Join(ctx, records, invite.Code, proof, input)
			done <- result{session: session, err: err}
		}()
	}
	close(start)
	winner, loser := <-done, <-done
	if winner.err != nil {
		winner, loser = loser, winner
	}
	if winner.err != nil || winner.session == "" || !errors.Is(loser.err, ErrRegistered) || loser.session != "" {
		t.Fatalf("expected one successful signup and one duplicate: %v, %v", winner.err, loser.err)
	}
	check(1)
}
