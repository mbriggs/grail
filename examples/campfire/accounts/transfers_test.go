package accounts

import (
	"database/sql"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestTransfer(t *testing.T) {
	t.Parallel()
	db, previous := presenceDB(t)
	records := sqlite.Wrap(db)
	ctx := t.Context()
	if _, err := TransferToken(ctx, records, 2, 1); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("member issued admin transfer", err)
	}
	token, err := TransferToken(ctx, records, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, opErr := AcceptTransfer(ctx, records, token+"!", previous); !errors.Is(opErr, ErrUnauthorized) {
		t.Fatal(opErr)
	}
	if _, execErr := db.ExecContext(t.Context(), "UPDATE users SET name='changed', email_address='updated@example.org' WHERE id=2"); execErr != nil {
		t.Fatal(execErr)
	}
	next, err := AcceptTransfer(ctx, records, token, previous)
	if err != nil {
		t.Fatal(err)
	}
	if id, resumeErr := Resume(ctx, records, next); resumeErr != nil || id != 2 {
		t.Fatal(id, resumeErr)
	}
	if _, opErr := Resume(ctx, records, previous); !errors.Is(opErr, ErrUnauthorized) {
		t.Fatal("old session survived", opErr)
	}
	if _, acceptTransferErr := AcceptTransfer(ctx, records, token, ""); acceptTransferErr != nil {
		t.Fatal("link should be reusable", acceptTransferErr)
	}
	if _, execErr := db.ExecContext(t.Context(), "UPDATE users SET password_digest='changed' WHERE id=2"); execErr != nil {
		t.Fatal(execErr)
	}
	if _, opErr := AcceptTransfer(ctx, records, token, ""); !errors.Is(opErr, ErrUnauthorized) {
		t.Fatal("old password", opErr)
	}
	fresh, err := TransferToken(ctx, records, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AcceptTransfer(ctx, records, fresh, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE users SET status='deactivated' WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	if _, err := AcceptTransfer(ctx, records, fresh, ""); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("inactive recipient", err)
	}
}

func TestTransferRecheck(t *testing.T) {
	t.Parallel()
	for _, change := range []record.Assignment[User]{Users.PasswordDigest.Set("changed"), Users.Status.Set("banned")} {
		db, previous := presenceDB(t)
		records := sqlite.Wrap(db)
		ctx := t.Context()
		token, err := TransferToken(ctx, records, 2, 2)
		if err != nil {
			t.Fatal(err)
		}
		user, err := Users.Find(ctx, records, 2)
		if err != nil {
			t.Fatal(err)
		}
		key, err := MentionKeys.Find(ctx, records, 1)
		if err != nil {
			t.Fatal(err)
		}
		links, err := transferLinks(key.Secret)
		if err != nil {
			t.Fatal(err)
		}
		if _, updateErr := Users.Update(ctx, records, 2, change); updateErr != nil {
			t.Fatal(updateErr)
		}
		if _, redeemErr := redeem(ctx, records, links, user, token, previous); !errors.Is(redeemErr, ErrUnauthorized) {
			t.Fatal(change.Name(), redeemErr)
		}
		if id, err := Resume(ctx, records, previous); err != nil || id != 1 {
			t.Fatal("lost previous session", id, err)
		}
		if n, err := Sessions.Count(ctx, records); n != 1 || err != nil {
			t.Fatal(n, err)
		}
	}
}

func TestTransferExpiry(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		// Start after the migrations, beyond synctest's initial clock.
		time.Sleep(time.Until(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)))
		db, previous := freshPresenceDB(t)
		records := sqlite.Wrap(db)
		ctx := t.Context()
		token, err := TransferToken(ctx, records, 2, 2)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(4*time.Hour - time.Second)
		if _, acceptTransferErr := AcceptTransfer(ctx, records, token, ""); acceptTransferErr != nil {
			t.Fatal(acceptTransferErr)
		}
		user, err := Users.Find(ctx, records, 2)
		if err != nil {
			t.Fatal(err)
		}
		key, err := MentionKeys.Find(ctx, records, 1)
		if err != nil {
			t.Fatal(err)
		}
		links, err := transferLinks(key.Secret)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
		if _, err := redeem(ctx, records, links, user, token, previous); !errors.Is(err, ErrUnauthorized) {
			t.Fatal("expired during write", err)
		}
		if id, err := Resume(ctx, records, previous); err != nil || id != 1 {
			t.Fatal("lost previous session", id, err)
		}
		if n, err := Sessions.Count(ctx, records); err != nil || n != 2 {
			t.Fatal(n, err)
		}
		if _, err := AcceptTransfer(ctx, records, token, previous); !errors.Is(err, ErrUnauthorized) {
			t.Fatal("expired", err)
		}
	})
}
