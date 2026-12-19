package accounts

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/testdb"
)

// Reproduce the interval after bcrypt and before the session write, using
// the exact user snapshot returned to the credential checker.
func TestSessionCredentialFence(t *testing.T) {
	links, err := NewMailLinks(strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{"password_digest='changed'", "email_address='changed@example.org'", "status='banned'", "status='deactivated'", "role='bot'"} {
		t.Run(change, func(t *testing.T) {
			ctx := t.Context()
			db, previous := presenceDB(t)
			checked, err := Users.Find(ctx, db, 2)
			if err != nil {
				t.Fatal(err)
			}
			link, err := links.resets.EncryptURL(resetFor(checked), time.Now().Add(resetLifetime))
			if err != nil {
				t.Fatal(err)
			}
			if email, err := links.ResetEmail(ctx, db, link); err != nil || email != checked.Email() {
				t.Fatal("expected a working reset link before the change", err)
			}
			if _, err := db.ExecContext(ctx, "UPDATE users SET "+change+" WHERE id=2"); err != nil {
				t.Fatal(err)
			}
			if email, err := links.ResetEmail(ctx, db, link); email != "" || !errors.Is(err, signed.ErrInvalid) {
				t.Fatal("stale link still revealed an address", err)
			}
			if token, err := links.Reset(ctx, db, link, "new password"); token != "" || !errors.Is(err, signed.ErrInvalid) {
				t.Fatal("accepted a stale reset link", err)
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

func TestViewerProfile(t *testing.T) {
	db, token := presenceDB(t)
	ctx := t.Context()
	viewer, err := CurrentViewer(ctx, db, token)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("DELETE FROM memberships WHERE user_id=1"); err != nil {
		t.Fatal(err)
	}
	p, err := viewer.Profile(ctx, db)
	if err != nil || p.Name != "Ada" || p.Email != "ada@example.org" || p.AvatarPath == "" {
		t.Fatal(p, err)
	}
	if _, err := db.Exec("UPDATE users SET status='banned' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if p, err := viewer.Profile(ctx, db); !errors.Is(err, sql.ErrNoRows) || p != (Profile{}) {
		t.Fatal("stale viewer read a banned profile", err)
	}
}

func TestProfilePartialUpdate(t *testing.T) {
	db, token := presenceDB(t)
	ctx := t.Context()
	earlier, err := Users.Find(ctx, db, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER unrelated BEFORE UPDATE OF name,email_address,password_digest ON users
 BEGIN SELECT raise(ABORT,'unrelated column written'); END`); err != nil {
		t.Fatal(err)
	}
	bio, email := "Sailing", " ADA@example.org "
	pool, queries := testdb.SQLiteQueries(t, db)
	edit := ProfileEdit{Bio: &bio, Email: &email}
	if next, err := UpdateProfile(ctx, pool, 1, token, edit); err != nil || next != "" {
		t.Fatal("bio edit touched unrelated fields", err)
	}
	// Load, begin, check the session and credentials, save, commit.
	if n := queries(); n != 5 {
		t.Fatalf("bio edit used %d statements", n)
	}
	if _, err := UpdateProfile(ctx, pool, 1, token, edit); err != nil || queries() != 4 {
		t.Fatal("unchanged profile should skip the write", err)
	}
	if user, err := Users.Find(ctx, db, 1); err != nil || user.Bio != bio || user.Name != "Ada" || user.Email() != "ada@example.org" {
		t.Fatal("unexpected profile after bio edit", err)
	}
	if _, err := db.Exec("DROP TRIGGER unrelated"); err != nil {
		t.Fatal(err)
	}
	earlier.Name = "Ada Lovelace"
	if _, err := earlier.saveProfile(ctx, db, token, nil); err != nil {
		t.Fatal(err)
	}
	if user, err := Users.Find(ctx, db, 1); err != nil || user.Bio != bio || user.Name != earlier.Name {
		t.Fatal("lost a concurrent edit", err)
	}
	if _, err := Users.Update(ctx, db, 1, Users.EmailAddress.Set("changed@example.org")); err != nil {
		t.Fatal(err)
	}
	if _, err := earlier.saveProfile(ctx, db, token, nil); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("stale credentials accepted", err)
	}
}

func TestProfileRotation(t *testing.T) {
	db, token := presenceDB(t)
	var failures int
	ctx := report.WithSubscriber(t.Context(), "disconnect", func(_ context.Context, e report.Event) {
		if e.Source == "session.disconnect" {
			failures++
		}
	})
	other, err := SignIn(ctx, db, "ada@example.org", "secret", "")
	if err != nil {
		t.Fatal(err)
	}
	// Change the digest after UPDATE RETURNING takes its snapshot. No
	// other writer can interleave on SQLite, but a trigger can.
	if _, err := db.Exec(`CREATE TRIGGER replace_digest AFTER UPDATE OF password_digest ON users
 WHEN NEW.password_digest != 'changed' BEGIN UPDATE users SET password_digest='changed' WHERE id=NEW.id; END`); err != nil {
		t.Fatal(err)
	}
	// Both devices read the same credentials before either starts its write.
	late, err := Users.Find(ctx, db, 1)
	if err != nil {
		t.Fatal(err)
	}
	late.Name = "Stale edit"
	late.PasswordDigest = "superseded digest"
	edit := ProfileEdit{Password: "new secret", Challenge: "secret"}
	if next, err := UpdateProfile(ctx, db, 1, token, edit); next != "" || !errors.Is(err, ErrUnauthorized) {
		t.Fatal("issued a session for a superseded password", err)
	}
	for _, session := range []string{token, other} {
		if _, err := Resume(ctx, db, session); err != nil {
			t.Fatal("failed rotation did not roll back", err)
		}
	}
	if _, err := db.Exec(`DROP TRIGGER replace_digest;
 CREATE TRIGGER cable_offline BEFORE INSERT ON grail_cable_messages BEGIN SELECT raise(ABORT,'offline'); END`); err != nil {
		t.Fatal(err)
	}
	next, err := UpdateProfile(ctx, db, 1, token, edit)
	if err != nil || failures != 1 {
		t.Fatal("rotation during disconnect failure", err, failures)
	}
	if stale, err := late.saveProfile(ctx, db, other, nil); !errors.Is(err, ErrUnauthorized) || stale != "" {
		t.Fatal("second rotation succeeded from a stale snapshot", err)
	}
	if _, err := Resume(ctx, db, next); err != nil {
		t.Fatal(err)
	}
	if count, err := Sessions.Count(ctx, db); err != nil || count != 1 || failures != 1 {
		t.Fatal("expected one new session and one disconnect attempt", count, failures, err)
	}
	for _, session := range []string{token, other} {
		if _, err := Resume(ctx, db, session); !errors.Is(err, ErrUnauthorized) {
			t.Fatal("revoked session survived cable failure", err)
		}
	}
}

// A promotion committed after authentication cannot grant new privileges
// to a request carrying the old session. Demotion must take effect too.
func TestSessionSnapshot(t *testing.T) {
	ctx := t.Context()
	db, token := presenceDB(t)
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec("ALTER TABLE sessions ADD COLUMN extra TEXT; ALTER TABLE users ADD COLUMN extra TEXT")
	exec("INSERT INTO users(name,password_digest,status) VALUES('Banned','x','banned')")
	admin, err := CurrentViewer(ctx, db, token)
	if err != nil || !admin.Administrator {
		t.Fatal(admin, err)
	}
	check := func(viewer Viewer) {
		t.Helper()
		settings, err := viewer.AccountSettings(ctx, db)
		if err != nil || settings.Admin {
			t.Error("admin controls", settings.Admin, err)
		}
		person, err := viewer.Person(ctx, db, 2)
		if err != nil || person.Email != "" || person.CanBan || person.CanTransfer {
			t.Error("privileged profile", person.Email != "", person.CanBan, person.CanTransfer, err)
		}
		page, err := viewer.People(ctx, db, 1, true)
		if err != nil || len(page.Members) == 0 {
			t.Fatal(err)
		}
		for _, member := range page.Members {
			if member.Manage || member.Banned {
				t.Error("privileged directory", member.ID)
			}
		}
	}
	exec("UPDATE users SET role='member' WHERE id=1")
	check(admin)
	member, err := CurrentViewer(ctx, db, token)
	if err != nil || member.Administrator {
		t.Fatal(member, err)
	}
	exec("BEGIN; DELETE FROM sessions; UPDATE users SET role='administrator' WHERE id=1; COMMIT")
	check(member)
	if _, err := CurrentViewer(ctx, db, token); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
}
