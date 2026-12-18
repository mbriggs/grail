package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/internal/testdb"
)

// The second request sees the old activity through MVCC, then waits on
// the row. Release the lock with a refresh, rollback, sign-out or ban.
func TestSessionActivity(t *testing.T) {
	t.Parallel()
	for _, outcome := range []string{"commit", "rollback", "revoke", "ban"} {
		t.Run(outcome, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			db := database(t)
			admin, _ := installed(t, db)
			token := admin.cookies["session_token"].Value
			_, err := db.Exec(ctx, "UPDATE sessions SET last_active_at=now()-interval '2 hours'")
			check(t, err)
			tx, err := db.Begin(ctx)
			check(t, err)
			defer tx.Rollback(ctx)
			first := chat.Device{IP: "127.0.0.1", UserAgent: "first"}
			next := chat.Device{IP: "127.0.0.2", UserAgent: "second"}
			winner, err := chat.Resume(ctx, tx, token, first)
			check(t, err)
			switch outcome {
			case "ban":
				_, err = chat.Users.Update(ctx, tx, winner.UserID, chat.Users.Status.Set("banned"))
				check(t, err)
			case "revoke":
				_, err = chat.Sessions.Destroy(ctx, tx, winner.ID)
				check(t, err)
			}
			type result struct {
				row chat.Session
				err error
			}
			done := make(chan result, 1)
			second, err := db.Acquire(ctx)
			check(t, err)
			pid := int32(second.Conn().PgConn().PID())
			go func() {
				defer second.Release()
				s, err := chat.Resume(ctx, second, token, next)
				done <- result{s, err}
			}()
			testdb.WaitForBlock(t, ctx, tx, pid, done)
			want := first
			if outcome == "rollback" {
				check(t, tx.Rollback(ctx))
				want = next
			} else {
				check(t, tx.Commit(ctx))
			}
			got := <-done
			if outcome == "revoke" || outcome == "ban" {
				if !errors.Is(got.err, chat.ErrUnauthorized) || got.row.User != nil {
					t.Fatal("revoked session resumed", got.err)
				}
				return
			}
			check(t, got.err)
			stored, err := chat.Sessions.Find(ctx, db, winner.ID)
			check(t, err)
			if got.row.User == nil || got.row.User.ID != winner.UserID {
				t.Fatal("lost session owner")
			}
			for _, s := range []chat.Session{got.row, stored} {
				if s.UserAgent != want.UserAgent || s.IPAddress != want.IP || !s.LastActiveAt.Equal(stored.LastActiveAt) {
					t.Fatalf("wanted %s activity, returned %q and stored %q", want.UserAgent, got.row.UserAgent, stored.UserAgent)
				}
			}
			if outcome == "commit" && !stored.LastActiveAt.Equal(winner.LastActiveAt) {
				t.Fatal("refreshed twice")
			}
		})
	}
}
