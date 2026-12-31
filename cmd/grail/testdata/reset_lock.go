package domain

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"example.com/shop/internal/testapp"
	"github.com/mbriggs/grail/mailer"
	adapter "github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/signed"
)

// Start from the verified account snapshot immediately after hashing.
func TestResetWait(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	pool := testapp.Database(t)
	db := adapter.Wrap(pool)
	user, err := Users.Create(ctx, db, Users.EmailAddress.Set("blocked@example.org"), Users.PasswordDigest.Set("original"))
	if err != nil {
		t.Fatal(err)
	}
	secret := strings.Repeat("12", 32)
	p, err := NewPasswords(secret)
	if err != nil {
		t.Fatal(err)
	}
	var trace []string
	check := func(step, token string) {
		t.Helper()
		if err := p.Check(ctx, db, token); err == nil {
			trace = append(trace, step+"=yes")
		} else if !errors.Is(err, signed.ErrInvalid) {
			t.Fatal(step, err)
		} else {
			trace = append(trace, step+"=no")
		}
	}
	issue := func(links *signed.Encryptor[resetRequest], lifetime time.Duration) string {
		t.Helper()
		token, err := links.EncryptURL(resetFor(user), time.Now().Add(lifetime))
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	sibling := issue(p.links, p.lifetime)
	check("issued", sibling)
	session, err := startSession(ctx, db, user, "")
	if err != nil {
		t.Fatal(err)
	}
	check("session", sibling)
	otherPurpose := func(purpose string) string {
		t.Helper()
		other, err := signed.NewEncryptor[resetRequest](purpose, bytes.Repeat([]byte{0x12}, 32))
		if err != nil {
			t.Fatal(err)
		}
		return issue(other, p.lifetime)
	}
	if err := p.Check(ctx, db, otherPurpose("password-reset")); !errors.Is(err, signed.ErrInvalid) {
		t.Fatal("accepted legacy policy", err)
	}
	check("other-purpose", otherPurpose("email-change/"+p.lifetime.String()))
	previous, err := newPasswords(secret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	var sent mailer.Message
	worker := PasswordMailer{
		Passwords: previous, Origin: "https://shop.example", From: "support@example.org",
		Deliver: func(_ context.Context, m mailer.Message) error { sent = m; return nil },
	}
	poll, err := worker.Poll(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := RequestReset(ctx, db, user.EmailAddress); err != nil {
		t.Fatal(err)
	}
	if worked, err := poll(ctx); !worked || err != nil {
		t.Fatal(worked, err)
	}
	if !strings.Contains(sent.Body, "within 1 hour") || !strings.Contains(string(sent.HTML), "within 1 hour") {
		t.Fatal("reset notice did not follow the configured lifetime")
	}
	check("other-lifetime", issue(previous.links, previous.lifetime))
	check("expired", issue(p.links, -time.Minute))
	change := func(email string) {
		t.Helper()
		address, err := NormalizeEmail(email)
		if err != nil {
			t.Fatal(err)
		}
		n, err := Users.Where(Users.ID.Eq(user.ID)).UpdateAll(ctx, db, Users.EmailAddress.Set(address))
		if err != nil || n != 1 {
			t.Fatal(n, err)
		}
	}
	change(" BLOCKED-CHANGED@example.org ")
	check("changed-email", sibling)
	change(" BLOCKED@EXAMPLE.ORG ")
	check("restored-email", sibling)
	// hold writer
	deadline := time.Now().Add(time.Second)
	token, err := p.links.EncryptURL(resetFor(user), deadline)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- p.replace(ctx, adapter.Wrap(writer), user, token, "replacement") }()
	for !waiting() {
		select {
		case err := <-done:
			t.Fatal("reset did not block", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
	if _, err := p.links.Decrypt(token); err != nil {
		t.Fatal("link expired before contention", err)
	}
	<-time.After(time.Until(deadline))
	if err := release(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, signed.ErrInvalid) {
		t.Fatal("late reset", err)
	}
	current, err := Users.Find(ctx, db, user.ID)
	if err != nil || current.PasswordDigest != user.PasswordDigest {
		t.Fatal("late password committed", err)
	}
	if id, err := Resume(ctx, db, session.Token); err != nil || id != user.ID {
		t.Fatal("session not restored", err)
	}

	check("rollback", sibling)

	// Two callers already verified the same password revision before either wrote.
	fresh, err := p.links.EncryptURL(resetFor(user), time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for _, digest := range []string{"one", "two"} {
		go func() { results <- p.replace(ctx, db, user, fresh, digest) }()
	}
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, signed.ErrInvalid) {
		t.Fatal("expected one winner", first, second)
	}
	check("changed-password", sibling)
	t.Log("reset policy", strings.Join(trace, ","))
	if _, err := startSession(ctx, db, user, ""); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("stale sign-in", err)
	}
}
