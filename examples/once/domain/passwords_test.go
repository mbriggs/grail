package domain

import (
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/signed"
)

func TestResetExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)))
		db, _ := presenceDB(t)
		ctx := t.Context()
		links, err := NewPasswords(strings.Repeat("ab", 32))
		if err != nil {
			t.Fatal(err)
		}
		user, err := Users.Find(ctx, db, 1)
		if err != nil {
			t.Fatal(err)
		}
		token, err := links.links.EncryptURL(resetFor(user), time.Now().Add(links.lifetime))
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(15*time.Minute - time.Millisecond)
		if email, err := links.ResetEmail(ctx, db, token); err != nil || email == "" {
			t.Fatal(email, err)
		}
		time.Sleep(time.Millisecond)
		if _, err := links.ResetEmail(ctx, db, token); !errors.Is(err, signed.ErrInvalid) {
			t.Fatal("expired username", err)
		}
		if got, err := links.Reset(ctx, db, token, "new password"); !errors.Is(err, signed.ErrInvalid) || got != "" {
			t.Fatal("expired link created a session", err)
		}
	})
}
