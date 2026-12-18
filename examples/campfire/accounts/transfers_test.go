package accounts

import (
	"database/sql"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestTransfer(t *testing.T) {
	db, previous := presenceDB(t)
	ctx := t.Context()
	if _, err := TransferToken(ctx, db, 2, 1); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("member issued admin transfer", err)
	}
	token, err := TransferToken(ctx, db, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AcceptTransfer(ctx, db, token+"!", previous); err != ErrUnauthorized {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE users SET name='changed', email_address='updated@example.org' WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	next, err := AcceptTransfer(ctx, db, token, previous)
	if err != nil {
		t.Fatal(err)
	}
	if id, err := Resume(ctx, db, next); err != nil || id != 2 {
		t.Fatal(id, err)
	}
	if _, err := Resume(ctx, db, previous); err != ErrUnauthorized {
		t.Fatal("old session survived", err)
	}
	if _, err := AcceptTransfer(ctx, db, token, ""); err != nil {
		t.Fatal("link should be reusable", err)
	}
	if _, err := db.Exec("UPDATE users SET password_digest='changed' WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	if _, err := AcceptTransfer(ctx, db, token, ""); err != ErrUnauthorized {
		t.Fatal("old password", err)
	}
	fresh, err := TransferToken(ctx, db, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AcceptTransfer(ctx, db, fresh, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE users SET status='deactivated' WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	if _, err := AcceptTransfer(ctx, db, fresh, ""); err != ErrUnauthorized {
		t.Fatal("inactive recipient", err)
	}
}

func TestTransferRecheck(t *testing.T) {
	for _, change := range []string{"password_digest='changed'", "status='banned'"} {
		db, previous := presenceDB(t)
		ctx := t.Context()
		token, err := TransferToken(ctx, db, 2, 2)
		if err != nil {
			t.Fatal(err)
		}
		user, err := Users.Find(ctx, db, 2)
		if err != nil {
			t.Fatal(err)
		}
		key, err := MentionKeys.Find(ctx, db, 1)
		if err != nil {
			t.Fatal(err)
		}
		links, err := transferLinks(key.Secret)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("UPDATE users SET " + change + " WHERE id=2"); err != nil {
			t.Fatal(err)
		}
		if _, err := redeem(ctx, db, links, user, token, previous); err != ErrUnauthorized {
			t.Fatal(change, err)
		}
		if id, err := Resume(ctx, db, previous); err != nil || id != 1 {
			t.Fatal("lost previous session", id, err)
		}
		if n, err := Sessions.Count(ctx, db); n != 1 || err != nil {
			t.Fatal(n, err)
		}
	}
}

func TestTransferExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Start after the migrations, beyond synctest's initial clock.
		time.Sleep(time.Until(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)))
		db, previous := presenceDB(t)
		ctx := t.Context()
		token, err := TransferToken(ctx, db, 2, 2)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(4*time.Hour - time.Second)
		if _, err := AcceptTransfer(ctx, db, token, ""); err != nil {
			t.Fatal(err)
		}
		user, err := Users.Find(ctx, db, 2)
		if err != nil {
			t.Fatal(err)
		}
		key, err := MentionKeys.Find(ctx, db, 1)
		if err != nil {
			t.Fatal(err)
		}
		links, err := transferLinks(key.Secret)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
		if _, err := redeem(ctx, db, links, user, token, previous); err != ErrUnauthorized {
			t.Fatal("expired during write", err)
		}
		if id, err := Resume(ctx, db, previous); err != nil || id != 1 {
			t.Fatal("lost previous session", id, err)
		}
		if n, err := Sessions.Count(ctx, db); err != nil || n != 2 {
			t.Fatal(n, err)
		}
		if _, err := AcceptTransfer(ctx, db, token, previous); err != ErrUnauthorized {
			t.Fatal("expired", err)
		}
	})
}
