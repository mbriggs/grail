package domain

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/signed"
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
			err = sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
				return changePassword(ctx, db, tx, checked, "stale reset")
			})
			if !errors.Is(err, signed.ErrInvalid) {
				t.Fatal("reset overwrote newer credentials or account status", err)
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

// Interleave another writer after the viewer read has released its rows.
type activityRace struct {
	*sql.DB
	beforeWrite func()
}

func (db activityRace) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	db.beforeWrite()
	return db.DB.ExecContext(ctx, query, args...)
}

func TestSessionActivity(t *testing.T) {
	db, token := presenceDB(t)
	ctx := WithDevice(t.Context(), "1.1.1.1", "first")
	session, err := Sessions.Sole(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	boundary := time.UnixMicro(session.LastActiveAt).Add(time.Hour)
	readOnly := activityRace{db, func() { t.Fatal("unexpected refresh") }}
	if _, err := currentViewer(ctx, readOnly, token, boundary); err != nil {
		t.Fatal(err)
	}
	now := boundary.Add(time.Microsecond)
	if _, err := currentViewer(t.Context(), readOnly, token, now); err != nil {
		t.Fatal(err)
	}
	if _, err := Resume(ctx, readOnly, token); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ name, change, agent string }{
		{"competing refresh", "", "winner"},
		{"rollback", "BEGIN; DELETE FROM sessions; ROLLBACK", "first"},
		{"revoked", "DELETE FROM sessions", ""},
		{"expired", "UPDATE sessions SET expires_at=1", ""},
		{"banned", "UPDATE users SET status='banned' WHERE id=1", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, token := presenceDB(t)
			start, err := Sessions.Sole(ctx, db)
			if err != nil {
				t.Fatal(err)
			}
			due := time.UnixMicro(start.LastActiveAt).Add(time.Hour + time.Microsecond)
			writes := 0
			race := activityRace{db, func() {
				writes++
				if tc.change == "" {
					other := WithDevice(t.Context(), "8.8.8.8", "winner")
					if _, err := currentViewer(other, db, token, due); err != nil {
						t.Fatal(err)
					}
					return
				}
				if _, err := db.ExecContext(ctx, tc.change); err != nil {
					t.Fatal(err)
				}
			}}
			v, err := currentViewer(ctx, race, token, due)
			if writes != 1 {
				t.Fatal(writes)
			}
			if tc.agent == "" {
				if !errors.Is(err, ErrUnauthorized) || v != (Viewer{}) {
					t.Fatal(v, err)
				}
				if n, err := Sessions.Where(Sessions.UserAgent.Eq("first")).Count(ctx, db); err != nil || n != 0 {
					t.Fatal(n, err)
				}
				return
			}
			if err != nil || v.UserID != start.UserID {
				t.Fatal(v, err)
			}
			end, err := Sessions.Sole(ctx, db)
			if err != nil || end.UserAgent != tc.agent || end.LastActiveAt != due.UnixMicro() || end.ExpiresAt != start.ExpiresAt {
				t.Fatal(end.UserAgent, end.LastActiveAt, err)
			}
		})
	}
}
