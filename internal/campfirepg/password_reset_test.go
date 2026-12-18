package main

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/internal/campfirepg/web"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/record"
)

const resets = "/session/password_resets"
const resetOrigin = "https://campfire.example.org"

func drainResetMail(t *testing.T, db *pgxpool.Pool) []mailer.Message {
	t.Helper()
	w, err := buildWorker(db, web.Config{Origin: resetOrigin}, []string{"campfire.password_reset"})
	check(t, err)
	check(t, w.Drain(t.Context()))
	letters, err := deliveries.All(t.Context(), db)
	check(t, err)
	return letters
}

func deliverResets(t *testing.T, db *pgxpool.Pool, want int) []string {
	t.Helper()
	letters := drainResetMail(t, db)
	if len(letters) != want {
		t.Fatalf("got %d reset messages, want %d", len(letters), want)
	}
	var links []string
	for _, m := range letters {
		link, _, _ := strings.Cut(m.Body, "\n")
		if m.To[0].Address != "ada@example.org" || m.Subject != "Reset your password" || !strings.HasPrefix(link, resetOrigin+resets+"/") || !strings.Contains(m.Body, "15 minutes") {
			t.Fatal("invalid reset message")
		}
		links = append(links, strings.TrimPrefix(link, resetOrigin))
	}
	return links
}

func TestPasswordReset(t *testing.T) {
	t.Parallel()
	db := database(t)
	ctx := t.Context()
	b := newBrowser(web.Routes(db))
	expect(t, b.request(resets+"/new", nil, nil), 302, "/first_run")
	admin, _ := installed(t, db)
	old := admin.cookies["session_token"].Value
	login := b.request("/session/new", nil, nil)
	expect(t, login, 200, "")
	if !strings.Contains(login.Body.String(), resets+"/new") {
		t.Fatal("missing reset link")
	}
	for _, email := range []string{"unknown@example.org", " ADA@example.org ", "ada@example.org"} {
		expect(t, b.request(resets+"/new", nil, nil), 200, "")
		expect(t, b.request("http://untrusted.example.org"+resets, url.Values{"email_address": {email}}, nil), 302, resets+"/new")
		page := b.request(resets+"/new", nil, nil)
		expect(t, page, 200, "")
		if !strings.Contains(page.Body.String(), "Check your email for a link to choose a new password.") {
			t.Fatal("missing notice")
		}
	}
	links := deliverResets(t, db, 2)
	if links[0] == links[1] {
		t.Fatal("duplicate tokens")
	}
	preview := b.request(links[0], nil, nil)
	expect(t, preview, 200, "")
	if preview.Header().Get("Referrer-Policy") != "no-referrer" || strings.Contains(preview.Body.String(), links[0]) {
		t.Fatal("reset link exposure")
	}
	for _, bad := range [][]string{nil, {"  "}, {strings.Repeat("a", 73)}, {"two", "values"}} {
		expect(t, b.request(links[0], url.Values{"_method": {"PATCH"}, "password": bad}, nil), 400, "")
	}
	change := url.Values{"_method": {"PATCH"}, "password": {"new password"}, "user[role]": {"bot"}}
	expect(t, b.request(links[0], change, nil), 302, "/")
	expect(t, b.request(profilePath, nil, nil), 200, "")
	if _, err := chat.Resume(ctx, db, old, chat.Device{}); !errors.Is(err, chat.ErrUnauthorized) {
		t.Fatal("old session survived", err)
	}
	n, err := chat.Sessions.Count(ctx, db)
	check(t, err)
	if n != 1 {
		t.Fatal(n)
	}
	for _, link := range append(links, resets+"/bogus") {
		expect(t, b.request(link, nil, nil), 302, resets+"/new")
	}
	change.Set("password", "other password")
	expect(t, b.request(links[0], change, nil), 302, resets+"/new")
	page := b.request(resets+"/new", nil, nil)
	if !strings.Contains(page.Body.String(), "That link has expired.") {
		t.Fatal("missing expiry message")
	}
	_, err = chat.SignIn(ctx, db, "ada@example.org", "new password", chat.Device{})
	check(t, err)
}

// Anyone who can register a deliverable address must also be able to
// request a reset. Follow the two links from the existing-account email.
func TestPasswordResetMixedFields(t *testing.T) {
	t.Parallel()
	db := database(t)
	admin, _ := installed(t, db)
	b := newBrowser(web.Routes(db))
	expect(t, b.request(resets+"/new", nil, nil), 200, "")
	email := url.Values{"email_address": {"ada@example.org"}}
	if r := b.requestFile(resets, email, "email_address", "extra.txt", []byte("extra")); r.Code != 400 {
		t.Errorf("mixed email returned %d", r.Code)
	}
	checkResetState(t, db, 0, 0, 0)
	expect(t, b.request(resets, email, nil), 302, resets+"/new")
	link := deliverResets(t, db, 1)[0]
	expect(t, b.request(link, nil, nil), 200, "")
	change := url.Values{"_method": {"PATCH"}, "password": {"new password"}}
	if r := b.requestFile(link, change, "password", "extra.txt", []byte("extra")); r.Code != 400 {
		t.Errorf("mixed password returned %d", r.Code)
	}
	checkResetState(t, db, 1, 1, 0)
	expect(t, admin.request(profilePath, nil, nil), 200, "")
	expect(t, b.request(link, change, nil), 302, "/")
}

func TestPasswordResetRecipient(t *testing.T) {
	t.Parallel()
	db := database(t)
	ctx := t.Context()
	const domain = "@example.org"
	address := strings.Repeat("a", 980-len(domain)) + domain
	admin := newBrowser(web.Routes(db))
	expect(t, admin.request("/first_run", nil, nil), 200, "")
	input := signup()
	input.Set("user[email_address]", address)
	expect(t, admin.request("/first_run", input, nil), 302, "/")
	expect(t, admin.request("/account/edit", nil, nil), 200, "")
	expect(t, admin.request("/account", verifySetting(true), nil), 302, "/account/edit")
	account, err := chat.Accounts.Find(ctx, db, 1)
	check(t, err)
	invites := chat.Invitations{DB: db}
	check(t, invites.Request(ctx, account.JoinCode, address))
	worked, err := invites.DeliverOne(ctx, resetOrigin)
	check(t, err)
	notes, err := deliveries.All(ctx, db)
	check(t, err)
	if !worked || len(notes) != 1 || notes[0].To[0].Address != address {
		t.Fatal("expected existing-account notification")
	}
	login := resetOrigin + "/session/new?email_address=" + url.QueryEscape(address)
	reset := resetOrigin + resets + "/new"
	links := strings.Fields(decodedMail(t, notes[0]))
	if !slices.Contains(links, login) || !slices.Contains(links, reset) {
		t.Fatal("missing sign-in or password reset link")
	}
	b := newBrowser(web.Routes(db))
	page := b.request(login, nil, nil)
	expect(t, page, 200, "")
	if !strings.Contains(page.Body.String(), `value="`+address+`"`) {
		t.Fatal("sign-in address lost")
	}
	expect(t, b.request(reset, nil, nil), 200, "")
	for _, bad := range [][]string{{address, address}, {"bad\xff@example.org"}, {"x" + address}} {
		expect(t, b.request(resetOrigin+resets, url.Values{"email_address": bad}, nil), 400, "")
	}
	expect(t, b.request(resetOrigin+resets, url.Values{"email_address": {" " + strings.ToUpper(address) + " "}}, nil), 302, resets+"/new")
	notes = drainResetMail(t, db)
	if len(notes) != 2 || notes[1].To[0].Address != address || notes[1].Subject != "Reset your password" {
		t.Fatal("missing password reset")
	}
	link, _, _ := strings.Cut(decodedMail(t, notes[1]), "\n")
	expect(t, b.request(link, nil, nil), 200, "")
}

func TestPasswordResetPolicy(t *testing.T) {
	t.Parallel()
	db := database(t)
	ctx := t.Context()
	installed(t, db)
	off := newBrowser(web.Config{MailDisabled: true}.Routes(db))
	login := off.request("/session/new", nil, nil)
	expect(t, login, 200, "")
	if strings.Contains(login.Body.String(), resets) {
		t.Fatal("reset link with mail disabled")
	}
	expect(t, off.request(resets+"/new", nil, nil), 404, "")
	expect(t, off.request(resets, url.Values{"email_address": {"ada@example.org"}}, nil), 404, "")
	expect(t, off.request(resets+"/token", url.Values{"_method": {"PATCH"}, "password": {"new"}}, nil), 404, "")
	for _, state := range []string{"role='bot'", "role='member',status='banned'", "status='deactivated'"} {
		_, err := db.Exec(ctx, "UPDATE users SET "+state)
		check(t, err)
		check(t, chat.RequestPasswordReset(ctx, db, "ada@example.org"))
	}
	var pending int
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.pending WHERE queue='campfire.password_reset'").Scan(&pending))
	if pending != 0 {
		t.Fatal(pending)
	}
	_, err := db.Exec(ctx, "UPDATE users SET status='active'")
	check(t, err)
	check(t, chat.RequestPasswordReset(ctx, db, "ada@example.org"))
	_, err = db.Exec(ctx, "UPDATE users SET email_address='other@example.org'")
	check(t, err)
	deliverResets(t, db, 0)
}

func checkResetState(t *testing.T, db *pgxpool.Pool, wantTokens, wantLetters, wantPending int) {
	t.Helper()
	var tokens, letters, pending int
	check(t, db.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM password_resets),
		(SELECT count(*) FROM grail_jobs.deliveries),
		(SELECT count(*) FROM grail_jobs.pending WHERE queue='campfire.password_reset')`).Scan(&tokens, &letters, &pending))
	if tokens != wantTokens || letters != wantLetters || pending != wantPending {
		t.Fatalf("tokens=%d letters=%d pending=%d, want %d %d %d", tokens, letters, pending, wantTokens, wantLetters, wantPending)
	}
}

// Exercise both lock orders. When delivery wins, the change begins
// before the token commits and must still revoke it after waiting.
func TestPasswordResetDeliveryRace(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"email_address='new@example.org'", "status='banned'"} {
		for _, first := range []string{"change", "delivery"} {
			t.Run(change+"/"+first, func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
				defer cancel()
				db := database(t)
				installed(t, db)
				check(t, chat.RequestPasswordReset(ctx, db, "ada@example.org"))
				cfg := db.Config()
				cfg.MaxConns = 1
				pool, err := pgxpool.NewWithConfig(ctx, cfg)
				check(t, err)
				defer pool.Close()
				var workerPID int32
				check(t, pool.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&workerPID))
				worker, err := buildWorker(pool, web.Config{Origin: resetOrigin}, []string{"campfire.password_reset"})
				check(t, err)
				gate, err := db.Begin(ctx)
				check(t, err)
				defer gate.Rollback(ctx)
				update := "UPDATE users SET " + change + " WHERE id=1"
				if first == "change" {
					_, err = gate.Exec(ctx, update)
				} else {
					// Stop capture after the token insert, before acknowledgement.
					_, err = gate.Exec(ctx, "LOCK TABLE grail_jobs.deliveries IN SHARE MODE")
				}
				check(t, err)
				done := make(chan error, 1)
				go func() { done <- worker.Drain(ctx) }()
				testdb.WaitForBlock(t, ctx, gate, workerPID, done)
				want := 0
				if first == "delivery" {
					want = 1
					conn, err := db.Acquire(ctx)
					check(t, err)
					pid := int32(conn.Conn().PgConn().PID())
					changed := make(chan error, 1)
					go func() {
						defer conn.Release()
						_, err := conn.Exec(ctx, update)
						changed <- err
					}()
					testdb.WaitForBlockBy(t, ctx, gate, workerPID, pid, changed)
					check(t, gate.Commit(ctx))
					check(t, <-changed)
				} else {
					check(t, gate.Commit(ctx))
				}
				check(t, <-done)
				checkResetState(t, db, 0, want, 0)
			})
		}
	}
}

func TestPasswordResetDeliveryRetry(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := database(t)
	installed(t, db)
	check(t, chat.RequestPasswordReset(ctx, db, "ada@example.org"))
	_, err := db.Exec(ctx, "ALTER TABLE grail_jobs.deliveries ADD CONSTRAINT reject_mail CHECK (false) NOT VALID")
	check(t, err)
	w, err := buildWorker(db, web.Config{Origin: resetOrigin}, []string{"campfire.password_reset"})
	check(t, err)
	if err := w.Drain(ctx); !record.Constraint(err, record.CheckViolation, "reject_mail") {
		t.Fatalf("capture failure = %v", err)
	}
	checkResetState(t, db, 0, 0, 1)
	tag, err := db.Exec(ctx, `ALTER TABLE grail_jobs.deliveries DROP CONSTRAINT reject_mail;
		UPDATE grail_jobs.pending SET available_at=clock_timestamp()
		WHERE queue='campfire.password_reset' AND attempts=1 AND failed_at IS NULL AND claim_token IS NULL`)
	check(t, err)
	if tag.RowsAffected() != 1 {
		t.Fatal("missing reset retry")
	}
	token := strings.TrimPrefix(deliverResets(t, db, 1)[0], resets+"/")
	checkResetState(t, db, 1, 1, 0)
	_, err = chat.PasswordResetOwner(ctx, db, token)
	check(t, err)
}

func TestPasswordResetRace(t *testing.T) {
	t.Parallel()
	db := database(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	admin, _ := installed(t, db)
	check(t, chat.RequestPasswordReset(ctx, db, "ada@example.org"))
	token := strings.TrimPrefix(deliverResets(t, db, 1)[0], resets+"/")
	_, err := db.Exec(ctx, "ALTER TABLE sessions ADD CONSTRAINT fail_reset CHECK (user_agent <> 'reject')")
	check(t, err)
	failed, err := chat.ResetPassword(ctx, db, token, "rejected", chat.Device{UserAgent: "reject"})
	if !record.Constraint(err, record.CheckViolation, "fail_reset") || failed.Token != "" || len(failed.Revoked) != 0 {
		t.Fatal("partial reset", err)
	}
	_, err = chat.Resume(ctx, db, admin.cookies["session_token"].Value, chat.Device{})
	check(t, err)
	barrier := &signupBarrier{Pool: db, ready: make(chan struct{})}
	type outcome struct {
		password string
		rotation chat.SessionRotation
		err      error
	}
	done := make(chan outcome, 2)
	for _, password := range []string{"first password", "second password"} {
		go func() {
			r, err := chat.ResetPassword(ctx, barrier, token, password, chat.Device{})
			done <- outcome{password, r, err}
		}()
	}
	winner, loser := <-done, <-done
	if winner.err != nil {
		winner, loser = loser, winner
	}
	if winner.err != nil || !errors.Is(loser.err, chat.ErrReset) || loser.rotation.Token != "" || len(winner.rotation.Revoked) != 1 {
		t.Fatal(winner.err, loser.err)
	}
	_, err = chat.Resume(ctx, db, winner.rotation.Token, chat.Device{})
	check(t, err)
	_, err = chat.SignIn(ctx, db, "ada@example.org", winner.password, chat.Device{})
	check(t, err)
}

func TestPasswordResetExpiryDuringLockWait(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	db := database(t)
	admin, _ := installed(t, db)
	check(t, chat.RequestPasswordReset(ctx, db, "ada@example.org"))
	token := strings.TrimPrefix(deliverResets(t, db, 1)[0], resets+"/")
	worker, err := db.Acquire(ctx)
	check(t, err)
	defer worker.Release()
	lock, err := db.Begin(ctx)
	check(t, err)
	defer lock.Rollback(context.Background())

	// Publish the deadline first. A later UPDATE would cause PostgreSQL
	// to recheck the DELETE predicate, hiding a wait on an unchanged row.
	var deadline time.Time
	check(t, worker.QueryRow(ctx, `UPDATE password_resets SET expires_at=clock_timestamp()+interval '1 second'
 RETURNING expires_at`).Scan(&deadline))
	_, err = lock.Exec(ctx, "SELECT FROM password_resets FOR UPDATE")
	check(t, err)
	pid := int32(worker.Conn().PgConn().PID())
	done := make(chan struct{})
	var rotation chat.SessionRotation
	var resetErr error
	go func() {
		defer close(done)
		rotation, resetErr = chat.ResetPassword(ctx, worker, token, "new password", chat.Device{})
	}()
	defer func() {
		cancel()
		<-done
	}()
	testdb.WaitForBlock(t, ctx, lock, pid, done)
	var live bool
	check(t, lock.QueryRow(ctx, "SELECT clock_timestamp()<$1", deadline).Scan(&live))
	_, err = lock.Exec(ctx, "SELECT pg_sleep_until($1)", deadline)
	check(t, err)
	check(t, lock.Commit(ctx))
	<-done
	if !live {
		t.Fatal("reset was not waiting before expiry")
	}
	if !errors.Is(resetErr, chat.ErrReset) || rotation.Token != "" || len(rotation.Revoked) != 0 {
		t.Fatalf("late redemption: %v", resetErr)
	}
	checkResetState(t, db, 1, 1, 0)
	_, err = chat.Resume(ctx, db, admin.cookies["session_token"].Value, chat.Device{})
	check(t, err)
	_, err = chat.SignIn(ctx, db, "ada@example.org", "secret123456", chat.Device{})
	check(t, err)
}

func TestPasswordResetInvalidation(t *testing.T) {
	t.Parallel()
	db := database(t)
	ctx := t.Context()
	installed(t, db)
	for i, change := range []string{
		"UPDATE password_resets SET expires_at=clock_timestamp()",
		"UPDATE users SET status='deactivated'",
		"UPDATE users SET status='banned'",
		"UPDATE users SET role='bot'",
		"UPDATE users SET email_address='changed@example.org'",
		"UPDATE users SET password_digest='changed'",
	} {
		_, err := db.Exec(ctx, "UPDATE users SET status='active',role='administrator',email_address='ada@example.org'")
		check(t, err)
		check(t, chat.RequestPasswordReset(ctx, db, "ada@example.org"))
		token := strings.TrimPrefix(deliverResets(t, db, i+1)[i], resets+"/")
		_, err = chat.PasswordResetOwner(ctx, db, token)
		check(t, err)
		rotation, err := chat.ResetPassword(ctx, changingUser{db, change}, token, "new password", chat.Device{})
		if !errors.Is(err, chat.ErrReset) || rotation.Token != "" {
			t.Fatal(change, err)
		}
		if _, err := chat.PasswordResetOwner(ctx, db, token); !errors.Is(err, chat.ErrReset) {
			t.Fatal(change, err)
		}
	}
}

func TestPasswordResetBudget(t *testing.T) {
	t.Parallel()
	db := database(t)
	installed(t, db)
	b := newBrowser(web.Routes(db))
	expect(t, b.request(resets+"/new", nil, nil), 200, "")
	for i, email := range []string{"ada@example.org", " ADA@example.org ", "Ada@example.org", "ada@example.org"} {
		expect(t, b.request(resets, url.Values{"email_address": {email}}, nil), 302, resets+"/new")
		if limited := b.cookies["reset_alert"].Value == "limited"; limited != (i == 3) {
			t.Fatal(i, limited)
		}
	}
	links := deliverResets(t, db, 3)
	values := url.Values{"_method": {"PATCH"}, "password": {"my password"}}
	for range 6 {
		expect(t, b.request(resets+"/invalid", values, nil), 302, resets+"/new")
		if b.cookies["reset_alert"].Value != "expired" {
			t.Fatal("early limit")
		}
	}
	expect(t, b.request(links[0], values, nil), 302, resets+"/new")
	if b.cookies["reset_alert"].Value != "limited" {
		t.Fatal("IP limit missed")
	}
	_, err := chat.PasswordResetOwner(t.Context(), db, strings.TrimPrefix(links[0], resets+"/"))
	check(t, err)
}
