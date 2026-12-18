package main

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/internal/campfirepg/web"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/record"
)

// Release both signups only once two PostgreSQL transactions exist. This
// puts both contenders past validation and the initial token lookup.
type signupBarrier struct {
	*pgxpool.Pool
	arrived atomic.Int32
	ready   chan struct{}
}

func (b *signupBarrier) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := b.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	if b.arrived.Add(1) == 2 {
		close(b.ready)
	}
	select {
	case <-b.ready:
		return tx, nil
	case <-ctx.Done():
		return nil, errors.Join(ctx.Err(), tx.Rollback(context.WithoutCancel(ctx)))
	}
}

func TestRegistrationCommitBoundary(t *testing.T) {
	db := database(t)
	_, path := installed(t, db)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	code := strings.TrimPrefix(path, "/join/")
	_, err := db.Exec(ctx, `UPDATE accounts SET verify_email_addresses=true;
	ALTER TABLE sessions ADD CONSTRAINT registration_fault CHECK (user_agent <> 'reject')`)
	check(t, err)
	invites := chat.Invitations{DB: db}
	const email = "bea@example.org"
	for range 2 {
		check(t, invites.Request(ctx, code, email))
		worked, err := invites.DeliverOne(ctx, web.Origin)
		check(t, err)
		if !worked {
			t.Fatal("missing verification delivery")
		}
	}
	letters, err := deliveries.All(ctx, db)
	check(t, err)
	if len(letters) != 2 {
		t.Fatal("expected two invitations")
	}
	var tokens [2]string
	for i, letter := range letters {
		link, err := url.Parse(strings.Fields(letter.Body)[0])
		check(t, err)
		tokens[i] = link.Query().Get("verification_token")
	}
	if tokens[0] == tokens[1] || tokens[0] == "" || tokens[1] == "" {
		t.Fatal("expected distinct verification tokens")
	}

	registration := chat.Registration{Name: " Bea ", EmailAddress: "unverified@example.org", Password: "example password"}
	assertState := func(members int) {
		t.Helper()
		var users, sessions, grants, rooms, remaining int
		check(t, db.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM users WHERE email_address=$1 AND name='Bea' AND role='member'),
			(SELECT count(*) FROM sessions s JOIN users u ON s.user_id=u.id WHERE u.email_address=$1),
			(SELECT count(*) FROM memberships m JOIN users u ON m.user_id=u.id WHERE u.email_address=$1),
			(SELECT count(*) FROM rooms WHERE kind='open'),
			(SELECT count(*) FROM email_verifications WHERE email_address=$1)`, email).Scan(&users, &sessions, &grants, &rooms, &remaining))
		if rooms == 0 || users != members || sessions != members || grants != members*rooms || remaining != 2-members {
			t.Fatalf("users=%d sessions=%d memberships=%d open rooms=%d tokens=%d", users, sessions, grants, rooms, remaining)
		}
	}
	session, err := invites.Join(ctx, code, tokens[0], registration, chat.Device{UserAgent: "reject"})
	if session != "" || !record.Constraint(err, record.CheckViolation, "registration_fault") {
		t.Fatalf("expected final session write to fail: %v", err)
	}
	assertState(0)

	// The same unique constraint name in a trigger's table must not
	// turn an unrelated failure into "email already registered".
	_, err = db.Exec(ctx, `
		CREATE SCHEMA audit;
		CREATE TABLE audit.users(email_address text UNIQUE);
		INSERT INTO audit.users VALUES ('bea@example.org');
		CREATE FUNCTION audit.register() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			INSERT INTO audit.users VALUES (NEW.email_address);
			RETURN NEW;
		END $$;
		CREATE TRIGGER audit_signup AFTER INSERT ON users
			FOR EACH ROW EXECUTE FUNCTION audit.register()`)
	check(t, err)
	session, err = invites.Join(ctx, code, tokens[0], registration, chat.Device{})
	var pg *pgconn.PgError
	if session != "" || errors.Is(err, chat.ErrRegistered) || !errors.As(err, &pg) ||
		pg.SchemaName != "audit" || pg.ConstraintName != "users_email_address_key" {
		t.Fatalf("expected native audit failure: %v", err)
	}
	assertState(0)
	// Even the same schema, table and constraint can describe a second
	// statement inside the trigger. This address was free at signup.
	_, err = db.Exec(ctx, `
		CREATE OR REPLACE FUNCTION audit.register() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			UPDATE public.users SET email_address = NEW.email_address WHERE id <> NEW.id;
			RETURN NEW;
		END $$`)
	check(t, err)
	session, err = invites.Join(ctx, code, tokens[0], registration, chat.Device{})
	if session != "" || errors.Is(err, chat.ErrRegistered) || !errors.As(err, &pg) ||
		pg.SchemaName != "public" || pg.TableName != "users" || pg.ConstraintName != "users_email_address_key" || pg.Where == "" {
		t.Fatalf("expected native nested update failure: %v", err)
	}
	assertState(0)
	_, err = db.Exec(ctx, "DROP TRIGGER audit_signup ON users")
	check(t, err)

	type result struct {
		index   int
		session string
		err     error
	}
	done := make(chan result, 2)
	barrier := &signupBarrier{Pool: db, ready: make(chan struct{})}
	contenders := chat.Invitations{DB: barrier}
	for i, token := range tokens {
		go func() {
			session, err := contenders.Join(ctx, code, token, registration, chat.Device{})
			done <- result{i, session, err}
		}()
	}
	winner, loser := <-done, <-done
	if winner.err != nil {
		winner, loser = loser, winner
	}
	if winner.err != nil || winner.session == "" || loser.session != "" || !errors.Is(loser.err, chat.ErrRegistered) {
		t.Fatalf("unexpected signup results: %v, %v", winner.err, loser.err)
	}
	assertState(1)
	a, err := invites.Lookup(ctx, code)
	check(t, err)
	if _, err := invites.Address(ctx, a, tokens[winner.index]); !errors.Is(err, chat.ErrVerify) {
		t.Fatal("winner token still valid", err)
	}
	if address, err := invites.Address(ctx, a, tokens[loser.index]); err != nil || address != email {
		t.Fatal("losing token did not roll back", err)
	}
}
