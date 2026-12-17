package domain

import (
	"errors"
	"testing"
)

// Reproduce the interval after bcrypt and before the session write, using
// the exact user snapshot returned to the credential checker.
func TestSessionCredentialFence(t *testing.T) {
	for _, change := range []string{"password_digest='changed'", "email_address='changed@example.org'", "status='banned'", "status='deactivated'", "role='bot'"} {
		t.Run(change, func(t *testing.T) {
			ctx := t.Context()
			db, previous := presenceDB(t)
			checked, err := Users.Find(ctx, db, 2)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.ExecContext(ctx, "UPDATE users SET "+change+" WHERE id=2"); err != nil {
				t.Fatal(err)
			}
			if token, err := startSession(ctx, db, checked, previous); token != "" || !errors.Is(err, ErrUnauthorized) {
				t.Fatal("accepted stale credentials", err)
			}
			if count, err := Sessions.Count(ctx, db); err != nil || count != 1 {
				t.Fatal(count, err)
			}
			if id, err := Resume(ctx, db, previous); err != nil || id != 1 {
				t.Fatal("failed sign-in replaced existing session", id, err)
			}
		})
	}
}
