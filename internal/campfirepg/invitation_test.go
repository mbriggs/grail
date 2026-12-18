package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime/quotedprintable"
	"net/mail"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/internal/campfirepg/web"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/deliveries"
)

func installed(t *testing.T, db *pgxpool.Pool) (*browser, string) {
	t.Helper()
	admin := newBrowser(web.Routes(db))
	expect(t, admin.request("/first_run", nil, nil), 200, "")
	expect(t, admin.request("/first_run", signup(), nil), 302, "/")
	a, err := chat.Accounts.Find(t.Context(), db, 1)
	check(t, err)
	path := "/join/" + a.JoinCode
	response := admin.request("/account/edit", nil, nil)
	expect(t, response, 200, "")
	if !strings.Contains(response.Body.String(), web.Origin+path) {
		t.Fatal("no copyable invitation")
	}
	return admin, path
}

func verifySetting(enabled bool) url.Values {
	v := url.Values{"_method": {"PATCH"}}
	const key = "account[settings][verify_email_addresses]"
	v.Set(key, "0")
	if enabled {
		v.Add(key, "1")
	}
	return v
}

func TestInvitationTrace(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := database(t)
	admin, path := installed(t, db)
	// Recreate the two open rooms and both private kinds in the Rails fixtures.
	_, err := db.Exec(ctx, "UPDATE rooms SET name='All Pets'")
	check(t, err)
	for _, room := range []struct{ kind, name string }{
		{"open", "HQ"}, {"closed", "Staff"}, {"direct", "Private conversation"},
	} {
		_, err := chat.Rooms.Create(ctx, db, chat.Rooms.CreatorID.Set(1), chat.Rooms.Kind.Set(room.kind), chat.Rooms.Name.Set(room.name))
		check(t, err)
	}
	guest := newBrowser(web.Routes(db))
	var steps [][2]any
	step := func(endpoint string, data url.Values) string {
		w := guest.request(endpoint, data, nil)
		loc := w.Header().Get("Location")
		steps = append(steps, [2]any{w.Code, strings.Replace(strings.Split(loc, "?")[0], path, "/join/:code", 1)})
		return loc
	}
	step("/join/invalid", nil)
	step(path, nil)
	data := signup()
	data.Set("user[name]", "Bea")
	data.Set("user[email_address]", "bea@example.org")
	data.Set("user[role]", "administrator")
	step(path, data)
	session := guest.cookies["session_token"]
	if session == nil {
		t.Fatalf("no session after signup: %v", steps)
	}
	s, err := chat.Resume(ctx, db, session.Value, chat.Device{})
	check(t, err)
	rooms, err := s.User.AccessibleRooms().Order(chat.Rooms.Name.Asc()).All(ctx, db)
	check(t, err)
	var names []string
	for _, room := range rooms {
		names = append(names, room.Name)
	}
	step(path, nil)
	expect(t, guest.request("/rooms/1", nil, nil), 200, "")
	step("/account/join_code", url.Values{})
	expect(t, guest.request("/account", verifySetting(true), nil), 403, "")
	step("/session", url.Values{"_method": {"DELETE"}})
	expect(t, guest.request(path, nil, nil), 200, "")
	loc := step(path, data)
	if loc != "/session/new?email_address=bea%40example.org" {
		t.Fatalf("duplicate address redirect: %s", loc)
	}
	expect(t, admin.request("/account", verifySetting(true), nil), 302, "/account/edit")
	step(path, nil)
	verify := path + "/email_verification"
	step(verify, nil)
	step(verify, url.Values{"email_address": {"new@example.org"}})
	got, err := json.Marshal(map[string]any{"steps": steps, "role": s.User.Role, "rooms": names})
	check(t, err)
	raw, err := os.ReadFile("testdata/invitation.json")
	check(t, err)
	var fixture map[string]any
	check(t, json.Unmarshal(raw, &fixture))
	want, err := json.Marshal(fixture)
	check(t, err)
	if string(got) != string(want) {
		t.Fatalf("Go %s\nRails %s", got, want)
	}
}

func TestVerificationLifetime(t *testing.T) {
	t.Parallel()
	db := database(t)
	ctx := t.Context()
	admin, path := installed(t, db)
	expect(t, admin.request("/account", verifySetting(true), nil), 302, "/account/edit")
	invites := chat.Invitations{DB: db}
	code := strings.TrimPrefix(path, "/join/")
	check(t, invites.Request(ctx, code, "bea@example.org"))

	// A worker can spend time waiting on locks before creating the token.
	// Bound issuance by two database clock samples inside one transaction.
	tx, err := db.Begin(ctx)
	check(t, err)
	defer tx.Rollback(ctx)
	var earliest time.Time
	check(t, tx.QueryRow(ctx, "SELECT clock_timestamp()+interval '24 hours'").Scan(&earliest))
	invites.DB = tx
	worked, err := invites.DeliverOne(ctx, web.Origin)
	check(t, err)
	if !worked {
		t.Fatal("missing verification delivery")
	}
	var fullDay bool
	check(t, tx.QueryRow(ctx, `SELECT expires_at BETWEEN $1 AND clock_timestamp()+interval '24 hours'
 FROM email_verifications`, earliest).Scan(&fullDay))
	if !fullDay {
		t.Fatal("verification deadline outside the issuance window")
	}
}

func TestVerificationRecipient(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), database(t)
	admin, path := installed(t, db)
	expect(t, admin.request("/account", verifySetting(true), nil), 302, "/account/edit")
	guest := newBrowser(web.Routes(db))
	verify := path + "/email_verification"
	expect(t, guest.request(verify, nil, nil), 200, "")
	invites := chat.Invitations{DB: db}
	code := strings.TrimPrefix(path, "/join/")
	// U+023A expands from two to three UTF-8 bytes on lowercasing.
	for _, raw := range []string{"bad\xff@example.org", strings.Repeat("Ⱥ", 323) + "@example.org"} {
		form := chat.Registration{Name: "Ada", EmailAddress: raw, Password: "password"}
		if form.Validate().First("email_address") == "" {
			t.Error("registration accepted invalid recipient")
		}
		expect(t, guest.request(verify, url.Values{"email_address": {raw}}, nil), 302, verify)
		if !strings.Contains(guest.request(verify, nil, nil).Body.String(), "Enter an email") {
			t.Error("verification accepted invalid recipient")
		}
		if err := invites.Request(ctx, code, raw); err == nil {
			t.Error("direct request accepted invalid recipient")
		}
	}
	if worked, err := invites.DeliverOne(ctx, web.Origin); err != nil || worked {
		t.Fatalf("unexpected verification job: %v, %v", worked, err)
	}
	const domain = "@example.org"
	address := strings.Repeat("a", 980-len(domain)) + domain
	check(t, invites.Request(ctx, code, " "+strings.ToUpper(address)+" "))
	worked, err := invites.DeliverOne(ctx, web.Origin)
	check(t, err)
	letters, err := deliveries.All(ctx, db)
	check(t, err)
	if !worked || len(letters) != 1 || letters[0].To[0].Address != address {
		t.Fatal("missing normalized recipient")
	}
	decodedMail(t, letters[0])
}

// Quoted-printable wrapping must preserve long URLs and token boundaries.
func decodedMail(t *testing.T, letter mailer.Message) string {
	t.Helper()
	letter.From.Address, letter.ID = "invite@example.org", "join@example.org"
	wire, err := letter.Encode(time.Now())
	check(t, err)
	msg, err := mail.ReadMessage(bytes.NewReader(wire))
	check(t, err)
	if msg.Header.Get("To") != letter.To[0].Address || msg.Header.Get("Content-Transfer-Encoding") != "quoted-printable" {
		t.Fatal("incorrect text delivery headers")
	}
	body, err := io.ReadAll(quotedprintable.NewReader(msg.Body))
	check(t, err)
	return strings.ReplaceAll(string(body), "\r\n", "\n")
}

func TestVerification(t *testing.T) {
	t.Parallel()
	db := database(t)
	ctx := t.Context()
	admin, path := installed(t, db)
	guest := newBrowser(web.Routes(db))
	verify := path + "/email_verification"
	expect(t, guest.request(verify, nil, nil), 302, path)
	expect(t, admin.request("/account", verifySetting(true), nil), 302, "/account/edit")
	expect(t, guest.request(verify, nil, nil), 200, "")
	expect(t, guest.request(path, signup(), nil), 302, verify)
	invites := chat.Invitations{DB: db}
	send := func(email string) string {
		t.Helper()
		expect(t, guest.request(verify, url.Values{"email_address": {email}}, nil), 302, verify)
		return guest.request(verify, nil, nil).Body.String()
	}
	drain := func(want bool) {
		t.Helper()
		worked, err := invites.DeliverOne(ctx, web.Origin)
		check(t, err)
		if worked != want {
			t.Fatalf("worker got %v want %v", worked, want)
		}
	}
	for _, bad := range []string{"invalid", "Name <name@example.org>", "a@example.org,b@example.org"} {
		if !strings.Contains(send(bad), "Enter an email") {
			t.Fatal("invalid recipient accepted")
		}
	}
	drain(false)
	for _, email := range []string{"ADA@example.org", "  Bea@EXAMPLE.org "} {
		if !strings.Contains(send(email), "Check your email") {
			t.Fatal("missing confirmation")
		}
		drain(true)
	}
	letters, err := deliveries.All(ctx, db)
	check(t, err)
	if len(letters) != 2 || letters[0].HTML != "" || letters[1].HTML != "" {
		t.Fatal("expected two text invitations")
	}
	signIn := "Sign in: " + web.Origin + "/session/new?email_address=ada%40example.org\n\nForgot your password? " + web.Origin + "/session/password_resets/new"
	if letters[0].Subject != "You already have an account on Campfire" || letters[0].Body != signIn || letters[1].To[0].Address != "bea@example.org" || letters[1].Subject != "Finish joining Campfire" || !strings.HasSuffix(letters[1].Body, "\n\nThis link will work for 1 day.") {
		t.Fatal("incorrect invitation delivery")
	}
	link, err := url.Parse(strings.Fields(letters[1].Body)[0])
	check(t, err)
	token := link.Query().Get("verification_token")
	if token == "" || link.Path != path {
		t.Fatal("missing email link")
	}
	form := guest.request(link.RequestURI(), nil, nil)
	expect(t, form, 200, "")
	if !strings.Contains(form.Body.String(), `value="bea@example.org" readonly`) || !strings.Contains(form.Body.String(), `name="verification_token" value="`+token+`"`) {
		t.Fatal("verified form lost identity")
	}
	data := signup()
	data.Set("verification_token", token)
	data.Set("user[email_address]", "forged@example.org")
	oversized, err := os.ReadFile("testdata/oversized.png")
	check(t, err)
	expect(t, guest.request(path, data, oversized), 302, link.RequestURI())
	expect(t, guest.request(path, data, nil), 302, "/")
	member, err := chat.Resume(ctx, db, guest.cookies["session_token"].Value, chat.Device{})
	check(t, err)
	if member.User.EmailAddress != "bea@example.org" || member.User.Role != "member" {
		t.Fatal("posted identity overrode verified identity")
	}
	draft := chat.Users.New()
	if draft.Role != member.User.Role || draft.Status != member.User.Status || !draft.CreatedAt.IsZero() || draft.ID != 0 {
		t.Fatalf("new user defaults: role %q, status %q, timestamp %v, id %d", draft.Role, draft.Status, draft.CreatedAt, draft.ID)
	}
	guest = newBrowser(web.Routes(db))
	expect(t, guest.request(link.RequestURI(), nil, nil), 302, verify)
	expect(t, guest.request(verify, nil, nil), 200, "")
	send("expires@example.org")
	drain(true)
	_, err = db.Exec(ctx, "UPDATE email_verifications SET expires_at=now() - interval '1 second'")
	check(t, err)
	letters, err = deliveries.All(ctx, db)
	check(t, err)
	expired, err := url.Parse(strings.Fields(letters[2].Body)[0])
	check(t, err)
	expect(t, guest.request(expired.RequestURI(), nil, nil), 302, verify)
	if !strings.Contains(guest.request(verify, nil, nil).Body.String(), "expired") {
		t.Fatal("missing expiry alert")
	}
	for range 3 {
		send("limit@example.org")
	}
	if !strings.Contains(send(" LIMIT@example.org "), "Too many requests") {
		t.Fatal("normalized limit missing")
	}
	var count int
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.pending").Scan(&count))
	if count != 3 {
		t.Fatalf("%d jobs queued", count)
	}
	expect(t, admin.request("/account/join_code", url.Values{}, nil), 302, "/account/edit")
	expect(t, guest.request(path, nil, nil), 404, "")
	expect(t, guest.request(verify, nil, nil), 404, "")
	for range 3 {
		drain(true)
	}
	drain(false)
	after, err := deliveries.All(ctx, db)
	check(t, err)
	if !reflect.DeepEqual(after, letters) {
		t.Fatal("mailed revoked invitation")
	}
	account, err := chat.Accounts.Find(ctx, db, 1)
	check(t, err)
	next := "/join/" + account.JoinCode
	disabled := newBrowser(web.Config{MailDisabled: true}.Routes(db))
	expect(t, disabled.request(next, nil, nil), 200, "")
	data = signup()
	data.Set("user[email_address]", "offline@example.org")
	expect(t, disabled.request(next, data, nil), 302, "/")
}

func TestJoinRechecksCodeAndPolicy(t *testing.T) {
	t.Parallel()
	db := database(t)
	_, path := installed(t, db)
	code := strings.TrimPrefix(path, "/join/")
	data := chat.Registration{Name: "Bea", EmailAddress: "bea@example.org", Password: "secret123456"}
	for _, tc := range []struct {
		change string
		want   error
	}{
		{"UPDATE accounts SET verify_email_addresses=true", chat.ErrVerify},
		{"UPDATE accounts SET join_code='rotated'", pgx.ErrNoRows},
	} {
		_, err := db.Exec(t.Context(), "UPDATE accounts SET verify_email_addresses=false")
		check(t, err)
		invites := chat.Invitations{DB: changingUser{db, tc.change}}
		if _, err = invites.Join(t.Context(), code, "", data, chat.Device{}); !errors.Is(err, tc.want) {
			t.Fatal("accepted stale invitation", err)
		}
	}
	n, err := chat.Users.Count(t.Context(), db)
	check(t, err)
	if n != 1 {
		t.Fatal("stale invite created user")
	}
}

func TestVerificationEnqueuePolicy(t *testing.T) {
	t.Parallel()
	db := database(t)
	admin, path := installed(t, db)
	code := strings.TrimPrefix(path, "/join/")
	var events []job.Event
	ctx := job.WithObserver(t.Context(), func(_ context.Context, e job.Event) { events = append(events, e) })
	send := func(disabled bool) {
		invites := chat.Invitations{DB: db, MailDisabled: disabled}
		check(t, invites.Request(ctx, code, "Guest@example.com"))
	}
	expect(t, admin.request("/account", verifySetting(false), nil), 302, "/account/edit")
	send(false)
	expect(t, admin.request("/account", verifySetting(true), nil), 302, "/account/edit")
	send(true)
	send(false)
	if len(events) != 3 {
		t.Fatal(events)
	}
	for i, e := range events {
		if e.Kind != job.Enqueue || e.InTransaction || e.Err != nil || e.Skipped != (i < 2) {
			t.Fatal(i, e)
		}
	}
	stats, err := job.Admin("campfire.verification").Stats(ctx, db)
	check(t, err)
	if stats.Ready != 1 || stats.Blocked != 0 {
		t.Fatal(stats)
	}
}

func TestVerificationConcurrency(t *testing.T) {
	t.Parallel()
	db := database(t)
	ctx := t.Context()
	admin, path := installed(t, db)
	expect(t, admin.request("/account", verifySetting(true), nil), 302, "/account/edit")
	guest := newBrowser(web.Routes(db))
	verify := path + "/email_verification"
	expect(t, guest.request(verify, nil, nil), 200, "")
	for _, address := range []string{"Bea@example.org", " bea@example.org ", "cal@example.org"} {
		expect(t, guest.request(verify, url.Values{"email_address": {address}}, nil), 302, verify)
	}
	q := job.Admin("campfire.verification")
	s, err := q.Stats(ctx, db)
	check(t, err)
	if s.Ready != 2 || s.Blocked != 1 {
		t.Fatal(s)
	}
	assertKeys := func(want int) {
		t.Helper()
		var n int
		check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.key_limits").Scan(&n))
		if n != want {
			t.Fatalf("got %d recipient limits, want %d", n, want)
		}
	}
	assertKeys(2)
	var waiting int64
	check(t, db.QueryRow(ctx, "SELECT id FROM grail_jobs.pending WHERE blocked AND queue=$1", string(q)).Scan(&waiting))
	var promoted []job.Event
	ctx = job.WithObserver(ctx, func(_ context.Context, e job.Event) {
		if e.Kind == job.ReleaseBlocked {
			promoted = append(promoted, e)
		}
	})
	invites := chat.Invitations{DB: db}
	for range 3 {
		worked, err := invites.DeliverOne(ctx, web.Origin)
		if !worked || err != nil {
			t.Fatal(worked, err)
		}
	}
	assertKeys(0)
	if len(promoted) != 1 || promoted[0].JobID != waiting || promoted[0].Queue != string(q) || !promoted[0].Released || promoted[0].InTransaction {
		t.Fatal(promoted)
	}
	letters, err := deliveries.All(ctx, db)
	check(t, err)
	if len(letters) != 3 || letters[0].To[0].Address != "bea@example.org" || letters[1].To[0].Address != "bea@example.org" || letters[2].To[0].Address != "cal@example.org" {
		t.Fatal(letters)
	}
}

func TestSelectedWorker(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := database(t)
	admin, path := installed(t, db)
	expect(t, admin.request("/account", verifySetting(true), nil), 302, "/account/edit")
	invites := chat.Invitations{DB: db}
	check(t, invites.Request(ctx, strings.TrimPrefix(path, "/join/"), "guest@example.com"))
	room, err := chat.Rooms.Create(ctx, db, chat.Rooms.CreatorID.Set(1), chat.Rooms.Kind.Set("closed"), chat.Rooms.Name.Set("Remove me"))
	check(t, err)
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return job.Queue[int64]("campfire.destroy_room").Enqueue(ctx, tx, room.ID) }))
	env := map[string]string{
		"DATABASE_URL":    db.Config().ConnString(),
		"CAMPFIRE_ORIGIN": "",
		"CAMPFIRE_MAIL":   "off",
	}
	var out bytes.Buffer
	getenv := func(k string) string { return env[k] }
	runWith := func(args []string) error { return runEnv(args, getenv, &out) }
	if err := runWith([]string{"work", "campfire.verification"}); err == nil {
		t.Fatal("disabled queue registered")
	}
	check(t, runWith([]string{"work"}))
	if _, err := chat.Rooms.Where(chat.Rooms.ID.Eq(room.ID)).First(ctx, db); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	messages, err := deliveries.All(ctx, db)
	check(t, err)
	if len(messages) != 0 {
		t.Fatal(messages)
	}
	env["CAMPFIRE_MAIL"] = "on"
	check(t, runWith([]string{"work", "campfire.ver*"}))
	check(t, runWith([]string{"mailbox"}))
	messages, err = deliveries.All(ctx, db)
	check(t, err)
	if len(messages) != 1 || messages[0].To[0].Address != "guest@example.com" {
		t.Fatal(messages)
	}
	m := messages[0]
	if out.String() != "To: "+m.To[0].Address+"\nSubject: "+m.Subject+"\n"+m.Body+"\n\n" {
		t.Fatal("mailbox output differs from captured verification mail")
	}
	// A newer writer can capture a rich delivery alongside the old invitation.
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return deliveries.Capture(ctx, tx, -1, mailer.Message{
			To: []mail.Address{{Address: "other@example.org"}}, Subject: "Notes", Body: "Text only", HTML: "<p>Notes</p>",
			Attachments: []mailer.Attachment{{Name: "notes.txt", Type: "text/plain", Data: []byte("Hi")}},
		})
	}))
	plain := out.String()
	out.Reset()
	check(t, runWith([]string{"mailbox"}))
	if out.String() != "To: other@example.org\nSubject: Notes\nText only\n\n"+plain {
		t.Fatal("mixed mailbox changed text or job order")
	}
	r, w := io.Pipe()
	check(t, r.Close())
	if err := runEnv([]string{"mailbox"}, getenv, w); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("mailbox output failure: %v", err)
	}
}

func TestScheduledVerificationExpiry(t *testing.T) {
	for _, backlog := range []string{"email_verifications", "password_resets", "recurring_executions"} {
		t.Run(backlog, func(t *testing.T) {
			t.Parallel()
			scheduledVerificationExpiry(t, backlog)
		})
	}
}

func scheduledVerificationExpiry(t *testing.T, backlog string) {
	db := database(t)
	ctx := t.Context()
	task, err := chat.VerificationCleanupTask()
	check(t, err)
	scheduler := job.Scheduler{Static: []job.Task{task}}
	check(t, scheduler.Sync(ctx, db))
	_, err = db.Exec(ctx, `INSERT INTO email_verifications(token_digest,email_address,expires_at) VALUES
 ('expired','old@example.com',now()-interval '1 minute'),
 ('active','new@example.com',now()+interval '1 minute');
 INSERT INTO users(name,email_address,password_digest) VALUES ('Ada','ada@example.org','unused');
 INSERT INTO password_resets(token_digest,user_id,expires_at) VALUES
 ('expired',1,now()-interval '1 minute'), ('active',1,now()+interval '1 minute');
 UPDATE grail_jobs.recurring_tasks SET next_at=now()`)
	check(t, err)
	// Any one full page must keep the same cleanup job runnable.
	switch backlog {
	case "email_verifications":
		_, err = db.Exec(ctx, `INSERT INTO email_verifications(token_digest,email_address,expires_at)
 SELECT n::text,'old@example.com',now()-interval '1 hour' FROM generate_series(1,500) n`)
	case "password_resets":
		_, err = db.Exec(ctx, `INSERT INTO password_resets(token_digest,user_id,expires_at)
 SELECT n::text,1,now()-interval '1 hour' FROM generate_series(1,500) n`)
	case "recurring_executions":
		_, err = db.Exec(ctx, `INSERT INTO grail_jobs.recurring_executions(task_key,run_at,job_id)
 SELECT 'old',now()-interval '8 days'-n*interval '1 second',-n FROM generate_series(1,501) n`)
	}
	check(t, err)
	n, err := scheduler.Tick(ctx, db)
	check(t, err)
	if n != 1 {
		t.Fatal(n)
	}
	worker, err := buildWorker(db, web.Config{MailDisabled: true}, nil)
	check(t, err)
	var id int64
	check(t, db.QueryRow(ctx, "SELECT id FROM grail_jobs.pending").Scan(&id))
	worked, err := worker.Queues[0](ctx)
	check(t, err)
	var remaining int
	var sameJob bool
	check(t, db.QueryRow(ctx, `SELECT
 (SELECT count(*) FROM email_verifications WHERE expires_at<=now())+
 (SELECT count(*) FROM password_resets WHERE expires_at<=now())+
 (SELECT count(*) FROM grail_jobs.recurring_executions WHERE task_key='old'),
 EXISTS(SELECT FROM grail_jobs.pending WHERE id=$1)`, id).Scan(&remaining, &sameJob))
	if !worked || remaining != 1 || !sameJob {
		t.Fatalf("first page worked=%t remaining=%d same job=%t", worked, remaining, sameJob)
	}
	check(t, worker.Drain(ctx))
	var markers []int64
	check(t, db.QueryRow(ctx, `SELECT (SELECT count(*) FROM grail_jobs.pending), array_agg(job_id)
 FROM grail_jobs.recurring_executions`).Scan(&remaining, &markers))
	if remaining != 0 || len(markers) != 1 || markers[0] != id {
		t.Fatalf("pending=%d markers=%v want only job %d", remaining, markers, id)
	}
	var tokens []string
	check(t, db.QueryRow(ctx, "SELECT array_agg(token_digest) FROM email_verifications").Scan(&tokens))
	if len(tokens) != 1 || tokens[0] != "active" {
		t.Fatal(tokens)
	}
	check(t, db.QueryRow(ctx, "SELECT array_agg(token_digest) FROM password_resets").Scan(&tokens))
	if len(tokens) != 1 || tokens[0] != "active" {
		t.Fatal(tokens)
	}
}

func TestWorkerRecoversBlockedVerification(t *testing.T) {
	t.Parallel()
	recoverVerification(t, false)
}
func TestDispatcherRecoversBlockedVerification(t *testing.T) {
	t.Parallel()
	recoverVerification(t, true)
}

func recoverVerification(t *testing.T, dispatcher bool) {
	db := database(t)
	ctx := t.Context()
	admin, path := installed(t, db)
	expect(t, admin.request("/account", verifySetting(true), nil), 302, "/account/edit")
	invites := chat.Invitations{DB: db}
	for _, email := range []string{"Guest@example.com", "guest@example.com"} {
		check(t, invites.Request(ctx, strings.TrimPrefix(path, "/join/"), email))
	}
	// Another transaction holds the waiting row while delivery frees the slot.
	tx, err := db.Begin(ctx)
	check(t, err)
	defer tx.Rollback(context.Background())
	var id int64
	check(t, tx.QueryRow(ctx, "SELECT id FROM grail_jobs.pending WHERE blocked AND queue='campfire.verification' FOR UPDATE").Scan(&id))
	delivered, err := invites.DeliverOne(ctx, web.Origin)
	check(t, err)
	if !delivered {
		t.Fatal("first delivery")
	}
	check(t, tx.Rollback(ctx))
	w, err := buildWorker(db, web.Config{Origin: web.Origin}, []string{"campfire.verification"})
	check(t, err)
	var released []int64
	monitor, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	observed := job.WithObserver(monitor, func(_ context.Context, e job.Event) {
		if e.Kind == job.ReleaseBlocked && e.Released {
			released = append(released, e.JobID)
			if dispatcher {
				cancel()
			}
		}
	})
	if dispatcher {
		check(t, runDispatcher(observed, db))
		// Promotion must leave the second message for the worker.
		letters, err := deliveries.All(ctx, db)
		check(t, err)
		if len(letters) != 1 || len(released) != 1 {
			t.Fatal(len(letters), released)
		}
		check(t, w.Drain(ctx))
	} else {
		check(t, w.Drain(observed))
	}
	messages, err := deliveries.All(ctx, db)
	check(t, err)
	if len(released) != 1 || released[0] != id || len(messages) != 2 {
		t.Fatal(released, len(messages))
	}
}

func TestBrowserSettings(t *testing.T) { runBrowser(t, "settings") }

func TestSettingPairs(t *testing.T) {
	t.Parallel()
	db := database(t)
	admin, _ := installed(t, db)
	const room = "account[settings][restrict_room_creation_to_administrators]"
	read := func() chat.Account {
		account, err := chat.Accounts.Find(t.Context(), db, 1)
		check(t, err)
		return account
	}
	before := read()
	for _, bad := range [][]string{{""}, {"1"}, {"true"}, {"0", "0"}, {"1", "0"}, {"1", "1"}, {"0", "true"}, {"0", "1", "1"}} {
		v := verifySetting(!before.VerifyEmailAddresses)
		v[room] = bad
		expect(t, admin.request("/account", v, nil), 400, "")
		expect(t, admin.request("/account", v, []byte("unused")), 400, "")
		if !reflect.DeepEqual(read(), before) {
			t.Fatalf("invalid pair %q changed account", bad)
		}
	}
	for _, pair := range [][]string{nil, {"0"}, {"0", "1"}} {
		v := verifySetting(!before.VerifyEmailAddresses)
		v[room] = pair
		expect(t, admin.requestFile("/account", v, room, "setting.txt", []byte("1")), 400, "")
		if !reflect.DeepEqual(read(), before) {
			t.Fatalf("file with values %q changed account", pair)
		}
	}
	v := verifySetting(!before.VerifyEmailAddresses)
	v.Set("account[settings][join_code]", "ignored")
	expect(t, admin.request("/account", v, nil), 302, "/account/edit")
	after := read()
	if after.VerifyEmailAddresses == before.VerifyEmailAddresses || after.RestrictRoomCreationToAdministrators != before.RestrictRoomCreationToAdministrators || after.RestrictCustomEmojiToAdministrators != before.RestrictCustomEmojiToAdministrators || after.JoinCode != before.JoinCode {
		t.Fatal("partial edit changed the wrong settings")
	}
}

func TestWorkerReport(t *testing.T) {
	db := database(t)
	_, err := db.Exec(t.Context(), `INSERT INTO grail_jobs.pending(queue,payload,environment)
 VALUES('campfire.destroy_room','"private-job-secret"','{"request_id":"cleanup-42"}')`)
	check(t, err)
	env := map[string]string{"DATABASE_URL": db.Config().ConnString(), "CAMPFIRE_MAIL": "off"}
	var logs bytes.Buffer
	previous := slog.Default()
	defer slog.SetDefault(previous)
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	err = runEnv([]string{"work", "campfire.destroy_room"}, func(key string) string { return env[key] }, io.Discard)
	if !errors.Is(err, job.ErrInvalidPayload) {
		t.Fatalf("worker error %T", err)
	}
	if strings.Contains(logs.String(), "private-job-secret") {
		t.Fatal("logged job contents")
	}
	var failure string
	for line := range strings.Lines(logs.String()) {
		if strings.Contains(line, "source=application.active_job") {
			failure = line
		}
	}
	for _, field := range []string{"source=application.active_job", "queue=campfire.destroy_room", "attempt=1", "job_id=", "request_id=cleanup-42"} {
		if !strings.Contains(failure, field) {
			t.Fatalf("missing %s in %q", field, logs.String())
		}
	}
}

func TestRequestReport(t *testing.T) {
	db := database(t)
	admin, _ := installed(t, db)
	db.Close()
	var logs bytes.Buffer
	previous := slog.Default()
	defer slog.SetDefault(previous)
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	w := admin.request("/account/edit?token=private-request-secret", nil, nil)
	id := w.Header().Get("X-Request-ID")
	if w.Code != 500 || id == "" || !strings.Contains(logs.String(), "request_id="+id) || !strings.Contains(logs.String(), "source=application.action_dispatch") || strings.Contains(logs.String(), "private-request-secret") {
		t.Fatalf("unexpected HTTP report for status %d: %q", w.Code, logs.String())
	}
}
