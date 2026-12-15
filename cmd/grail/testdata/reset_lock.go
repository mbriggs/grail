package domain

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/signed"
	// database import
)

// Start from the verified account snapshot immediately after hashing.
func TestResetWait(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	// open shop
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	user, err := Users.Create(ctx, db, Users.EmailAddress.Set("blocked@example.org"), Users.PasswordDigest.Set("original"))
	if err != nil {
		t.Fatal(err)
	}
	session, err := startSession(ctx, db, user, "")
	if err != nil {
		t.Fatal(err)
	}
	p, err := NewPasswords(strings.Repeat("12", 32))
	if err != nil {
		t.Fatal(err)
	}
	// hold writer
	deadline := time.Now().Add(time.Second)
	token, err := p.links.EncryptURL(resetFor(user), deadline)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- p.replace(ctx, writer, user, token, "replacement") }()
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
	if id, err := Resume(ctx, db, session); err != nil || id != user.ID {
		t.Fatal("session not restored", err)
	}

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
	if _, err := startSession(ctx, db, user, ""); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("stale sign-in", err)
	}
}
