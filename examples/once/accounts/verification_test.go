package accounts

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestVerificationExpiry(t *testing.T) {
	links, err := NewInvitationsByMail(strings.Repeat("da", 32))
	if err != nil {
		t.Fatal(err)
	}
	v := verification{"me@example.org", "code"}
	token, err := links.links.EncryptURL(v, time.Now().Add(-time.Second))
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
	db, _ := presenceDB(t)
	ctx := t.Context()
	invites, err := NewInvitationsByMail(strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	invite, err := Invitations.Find(ctx, db, 1)
	if err != nil {
		t.Fatal(err)
	}
	page, err := JoinPage(ctx, db, invite.Code)
	if err != nil || page.VerifyEmailAddresses {
		t.Fatal(page, err)
	}
	input := Registration{Name: "Guest", Email: "guest@example.org", Password: "secret"}
	if _, err := db.Exec("UPDATE accounts SET verify_email_addresses=1"); err != nil {
		t.Fatal(err)
	}
	if session, err := invites.Join(ctx, db, invite.Code, "", input); err != ErrRegistration || session != "" {
		t.Fatal("ignored verification requirement", err)
	}
	proof, err := invites.links.EncryptURL(verification{input.Email, invite.Code}, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if err := RotateInvite(ctx, db, 1); err != nil {
		t.Fatal(err)
	}
	if session, err := invites.Join(ctx, db, invite.Code, proof, input); !errors.Is(err, sql.ErrNoRows) || session != "" {
		t.Fatal("accepted a retired code", err)
	}
	if n, err := Users.Count(ctx, db); err != nil || n != 2 {
		t.Fatal(n, err)
	}
}
