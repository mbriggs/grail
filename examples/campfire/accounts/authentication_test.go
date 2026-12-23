package accounts

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/testdb"
)

// Reproduce the interval after bcrypt and before the session write, using
// the exact user snapshot returned to the credential checker.
func TestSessionCredentialFence(t *testing.T) {
	t.Parallel()
	links, err := NewMailLinks(strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []record.Assignment[User]{
		Users.PasswordDigest.Set("changed"), Users.EmailAddress.Set("changed@example.org"),
		Users.Status.Set("banned"), Users.Status.Set("deactivated"), Users.Role.Set("bot"),
	} {
		t.Run(fmt.Sprintf("%s='%v'", change.Name(), change.Value()), func(t *testing.T) {
			ctx := t.Context()
			db, previous := presenceDB(t)
			records := sqlite.Wrap(db)
			store := events.Store{DB: records}
			checked, err := Users.Find(ctx, records, 2)
			if err != nil {
				t.Fatal(err)
			}
			link, err := links.resets.EncryptURL(resetFor(checked), time.Now().Add(resetLifetime))
			if err != nil {
				t.Fatal(err)
			}
			if email, resetEmailErr := links.ResetEmail(ctx, records, link); resetEmailErr != nil || email != checked.Email() {
				t.Fatal("expected a working reset link before the change", resetEmailErr)
			}
			if _, updateErr := Users.Update(ctx, records, 2, change); updateErr != nil {
				t.Fatal(updateErr)
			}
			if email, resetEmailErr := links.ResetEmail(ctx, records, link); email != "" || !errors.Is(resetEmailErr, signed.ErrInvalid) {
				t.Fatal("stale link still revealed an address", resetEmailErr)
			}
			if token, resetErr := links.Reset(ctx, store, link, "new password"); token != "" || !errors.Is(resetErr, signed.ErrInvalid) {
				t.Fatal("accepted a stale reset link", resetErr)
			}
			if token, startSessionErr := startSession(ctx, records, checked, previous); token != "" || !errors.Is(startSessionErr, ErrUnauthorized) {
				t.Fatal("accepted stale credentials", startSessionErr)
			}
			err = records.Transaction(ctx, func(tx record.Tx) error {
				return changePassword(ctx, store, tx, checked, "stale reset")
			})
			if !errors.Is(err, signed.ErrInvalid) {
				t.Fatal("reset overwrote newer credentials or account status", err)
			}
			if count, err := Sessions.Count(ctx, records); err != nil || count != 1 {
				t.Fatal(count, err)
			}
			if id, err := Resume(ctx, records, previous); err != nil || id != 1 {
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
	t.Parallel()
	db, token := presenceDB(t)
	first := WithDevice(t.Context(), "1.1.1.1", "first")
	session, err := Sessions.Sole(first, sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	boundary := time.UnixMicro(session.LastActiveAt).Add(time.Hour)
	readOnly := sqlite.Wrap(activityRace{db, func() { t.Fatal("unexpected refresh") }})
	if _, err := currentViewer(first, readOnly, token, boundary); err != nil {
		t.Fatal(err)
	}
	now := boundary.Add(time.Microsecond)
	if _, err := currentViewer(t.Context(), readOnly, token, now); err != nil {
		t.Fatal(err)
	}
	if _, err := Resume(first, readOnly, token); err != nil {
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
			records := sqlite.Wrap(db)
			ctx := WithDevice(t.Context(), "1.1.1.1", "first")
			start, err := Sessions.Sole(ctx, records)
			if err != nil {
				t.Fatal(err)
			}
			due := time.UnixMicro(start.LastActiveAt).Add(time.Hour + time.Microsecond)
			writes := 0
			race := activityRace{db, func() {
				writes++
				if tc.change == "" {
					other := WithDevice(ctx, "8.8.8.8", "winner")
					if _, currentViewerErr := currentViewer(other, records, token, due); currentViewerErr != nil {
						t.Fatal(currentViewerErr)
					}
					return
				}
				if _, execErr := db.ExecContext(ctx, tc.change); execErr != nil {
					t.Fatal(execErr)
				}
			}}
			v, err := currentViewer(ctx, sqlite.Wrap(race), token, due)
			if writes != 1 {
				t.Fatal(writes)
			}
			if tc.agent == "" {
				if !errors.Is(err, ErrUnauthorized) || v != (Viewer{}) {
					t.Fatal(v, err)
				}
				if n, countErr := Sessions.Where(Sessions.UserAgent.Eq("first")).Count(ctx, records); countErr != nil || n != 0 {
					t.Fatal(n, countErr)
				}
				return
			}
			if err != nil || v.UserID != start.UserID {
				t.Fatal(v, err)
			}
			end, err := Sessions.Sole(ctx, records)
			if err != nil || end.UserAgent != tc.agent || end.LastActiveAt != due.UnixMicro() || end.ExpiresAt != start.ExpiresAt {
				t.Fatal(end.UserAgent, end.LastActiveAt, err)
			}
		})
	}
}

func TestViewerProfile(t *testing.T) {
	t.Parallel()
	db, token := presenceDB(t)
	records := sqlite.Wrap(db)
	ctx := t.Context()
	viewer, err := CurrentViewer(ctx, records, token)
	if err != nil {
		t.Fatal(err)
	}
	if _, execErr := db.ExecContext(t.Context(), "DELETE FROM memberships WHERE user_id=1"); execErr != nil {
		t.Fatal(execErr)
	}
	p, err := viewer.Profile(ctx, records)
	if err != nil || p.Name != "Ada" || p.Email != "ada@example.org" || p.AvatarPath == "" {
		t.Fatal(p, err)
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE users SET status='banned' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if p, err := viewer.Profile(ctx, records); !errors.Is(err, sql.ErrNoRows) || p != (Profile{}) {
		t.Fatal("stale viewer read a banned profile", err)
	}
}

func TestProfilePartialUpdate(t *testing.T) {
	t.Parallel()
	db, token := presenceDB(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	ctx := t.Context()
	earlier, err := Users.Find(ctx, records, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `CREATE TRIGGER unrelated BEFORE UPDATE OF name,email_address,password_digest ON users
 BEGIN SELECT raise(ABORT,'unrelated column written'); END`); err != nil {
		t.Fatal(err)
	}
	bio, email := "Sailing", " ADA@example.org "
	pool, queries := testdb.SQLiteQueries(t, db)
	poolStore := events.Store{DB: sqlite.Wrap(pool)}
	edit := ProfileEdit{Bio: &bio, Email: &email}
	if next, err := UpdateProfile(ctx, poolStore, 1, token, edit); err != nil || next != "" {
		t.Fatal("bio edit touched unrelated fields", err)
	}
	// Load, begin, check the session and credentials, save, commit.
	if n := queries(); n != 5 {
		t.Fatalf("bio edit used %d statements", n)
	}
	if _, err := UpdateProfile(ctx, poolStore, 1, token, edit); err != nil || queries() != 4 {
		t.Fatal("unchanged profile should skip the write", err)
	}
	if user, err := Users.Find(ctx, records, 1); err != nil || user.Bio != bio || user.Name != "Ada" || user.Email() != "ada@example.org" {
		t.Fatal("unexpected profile after bio edit", err)
	}
	if _, err := db.ExecContext(t.Context(), "DROP TRIGGER unrelated"); err != nil {
		t.Fatal(err)
	}
	earlier.Name = "Ada Lovelace"
	if _, err := earlier.saveProfile(ctx, store, token, nil); err != nil {
		t.Fatal(err)
	}
	if user, err := Users.Find(ctx, records, 1); err != nil || user.Bio != bio || user.Name != earlier.Name {
		t.Fatal("lost a concurrent edit", err)
	}
	if _, err := Users.Update(ctx, records, 1, Users.EmailAddress.Set("changed@example.org")); err != nil {
		t.Fatal(err)
	}
	if _, err := earlier.saveProfile(ctx, store, token, nil); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("stale credentials accepted", err)
	}
}

func TestProfileRotation(t *testing.T) {
	t.Parallel()
	db, token := presenceDB(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	var failures int
	ctx := report.WithSubscriber(t.Context(), "disconnect", func(_ context.Context, e report.Event) {
		if e.Source == "session.disconnect" {
			failures++
		}
	})
	other, err := SignIn(ctx, records, "ada@example.org", "secret", "")
	if err != nil {
		t.Fatal(err)
	}
	// Change the digest after UPDATE RETURNING takes its snapshot. No
	// other writer can interleave on SQLite, but a trigger can.
	if _, execErr := db.ExecContext(t.Context(), `CREATE TRIGGER replace_digest AFTER UPDATE OF password_digest ON users
 WHEN NEW.password_digest != 'changed' BEGIN UPDATE users SET password_digest='changed' WHERE id=NEW.id; END`); execErr != nil {
		t.Fatal(execErr)
	}
	// Both devices read the same credentials before either starts its write.
	late, err := Users.Find(ctx, records, 1)
	if err != nil {
		t.Fatal(err)
	}
	late.Name = "Stale edit"
	late.PasswordDigest = "superseded digest"
	edit := ProfileEdit{Password: "new secret", Challenge: "secret"}
	if next, updateProfileErr := UpdateProfile(ctx, store, 1, token, edit); next != "" || !errors.Is(updateProfileErr, ErrUnauthorized) {
		t.Fatal("issued a session for a superseded password", updateProfileErr)
	}
	for _, session := range []string{token, other} {
		if _, resumeErr := Resume(ctx, records, session); resumeErr != nil {
			t.Fatal("failed rotation did not roll back", resumeErr)
		}
	}
	if _, execErr := db.ExecContext(t.Context(), `DROP TRIGGER replace_digest;
 CREATE TRIGGER cable_offline BEFORE INSERT ON grail_cable_messages BEGIN SELECT raise(ABORT,'offline'); END`); execErr != nil {
		t.Fatal(execErr)
	}
	next, err := UpdateProfile(ctx, store, 1, token, edit)
	if err != nil || failures != 1 {
		t.Fatal("rotation during disconnect failure", err, failures)
	}
	if stale, err := late.saveProfile(ctx, store, other, nil); !errors.Is(err, ErrUnauthorized) || stale != "" {
		t.Fatal("second rotation succeeded from a stale snapshot", err)
	}
	if _, err := Resume(ctx, records, next); err != nil {
		t.Fatal(err)
	}
	if count, err := Sessions.Count(ctx, records); err != nil || count != 1 || failures != 1 {
		t.Fatal("expected one new session and one disconnect attempt", count, failures, err)
	}
	for _, session := range []string{token, other} {
		if _, err := Resume(ctx, records, session); !errors.Is(err, ErrUnauthorized) {
			t.Fatal("revoked session survived cable failure", err)
		}
	}
}

// A promotion committed after authentication cannot grant new privileges
// to a request carrying the old session. Demotion must take effect too.
func TestSessionSnapshot(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, token := presenceDB(t)
	records := sqlite.Wrap(db)
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec("ALTER TABLE sessions ADD COLUMN extra TEXT; ALTER TABLE users ADD COLUMN extra TEXT")
	exec("INSERT INTO users(name,password_digest,status) VALUES('Banned','x','banned')")
	admin, err := CurrentViewer(ctx, records, token)
	if err != nil || !admin.Administrator {
		t.Fatal(admin, err)
	}
	check := func(viewer Viewer) {
		t.Helper()
		settings, accountSettingsErr := viewer.AccountSettings(ctx, records)
		if accountSettingsErr != nil || settings.Admin {
			t.Error("admin controls", settings.Admin, accountSettingsErr)
		}
		person, accountSettingsErr := viewer.Person(ctx, records, 2)
		if accountSettingsErr != nil || person.Email != "" || person.CanBan || person.CanTransfer {
			t.Error("privileged profile", person.Email != "", person.CanBan, person.CanTransfer, accountSettingsErr)
		}
		page, accountSettingsErr := viewer.People(ctx, records, 1, true)
		if accountSettingsErr != nil || len(page.Members) == 0 {
			t.Fatal(accountSettingsErr)
		}
		for _, member := range page.Members {
			if member.Manage || member.Banned {
				t.Error("privileged directory", member.ID)
			}
		}
	}
	exec("UPDATE users SET role='member' WHERE id=1")
	check(admin)
	member, err := CurrentViewer(ctx, records, token)
	if err != nil || member.Administrator {
		t.Fatal(member, err)
	}
	exec("BEGIN; DELETE FROM sessions; UPDATE users SET role='administrator' WHERE id=1; COMMIT")
	check(member)
	if _, err := CurrentViewer(ctx, records, token); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
}
