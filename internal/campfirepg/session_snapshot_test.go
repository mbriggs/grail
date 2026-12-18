package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/internal/campfirepg/web"
	"github.com/mbriggs/grail/internal/testcases"
)

// The request uses this pool alone. Commit on another connection after
// the selected query has returned its rows, before a preload can begin.
type requestQueries struct {
	count, after int
	commit       func()
}

func (q *requestQueries) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	q.count++
	return ctx
}
func (q *requestQueries) TraceQueryEnd(_ context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {
	if q.count == q.after && q.commit != nil {
		q.commit()
	}
}

func traceRequest(t *testing.T, db *pgxpool.Pool, b *browser, after int, commit func()) *requestQueries {
	t.Helper()
	q := &requestQueries{}
	cfg := db.Config()
	cfg.ConnConfig.Tracer = q
	app, err := pgxpool.NewWithConfig(t.Context(), cfg)
	check(t, err)
	t.Cleanup(app.Close)
	b.handler = web.Routes(app)
	*q = requestQueries{after: after, commit: commit}
	return q
}

func TestSessionSnapshot(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"active", "deactivated"} {
		t.Run(status, func(t *testing.T) {
			ctx, db := t.Context(), database(t)
			browser, _ := installed(t, db)
			token := browser.cookies["session_token"].Value
			_, err := db.Exec(ctx, `ALTER TABLE sessions ADD COLUMN extra text;
 ALTER TABLE users ADD COLUMN extra text`)
			check(t, err)
			_, err = db.Exec(ctx, "UPDATE users SET role='member', status=$1", status)
			check(t, err)
			var changed int64
			q := traceRequest(t, db, browser, 1, func() {
				tag, e := db.Exec(ctx, `WITH revoked AS (DELETE FROM sessions RETURNING user_id)
 UPDATE users SET role='administrator',status='active' WHERE id IN(SELECT user_id FROM revoked)`)
				check(t, e)
				changed = tag.RowsAffected()
			})
			w := browser.request("/account/edit", nil, nil)
			if changed != 1 {
				t.Fatal("missed revocation")
			}
			t.Logf("initial %s status %d queries %d", status, w.Code, q.count)
			if status == "active" {
				expect(t, w, 200, "")
				if strings.Contains(w.Body.String(), "Regenerate join link") {
					t.Fatal("revoked member inherited later administrator controls")
				}
				if q.count != 2 {
					t.Fatalf("session and account used %d statements", q.count)
				}
			} else {
				expect(t, w, 302, "/session/new")
				if q.count != 1 {
					t.Fatal(q.count)
				}
			}
			if _, err := chat.Resume(ctx, db, token, chat.Device{}); !errors.Is(err, chat.ErrUnauthorized) {
				t.Fatal("revoked session", err)
			}
		})
	}
}

func TestSessionRevisions(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), database(t)
	admin, _ := installed(t, db)
	token := admin.cookies["session_token"].Value
	// Use distinct values even for columns that normally start identical.
	_, err := db.Exec(ctx, `UPDATE sessions SET user_agent='laptop',ip_address='127.0.0.2',
 last_active_at=now()-interval '15 minutes',created_at=now()-interval '2 hours';
 UPDATE users SET bio='reader',created_at=now()-interval '3 hours'`)
	check(t, err)
	expected, err := chat.Sessions.Preload(chat.Sessions.User).First(ctx, db)
	check(t, err)
	got, err := chat.Resume(ctx, db, token, chat.Device{})
	check(t, err)
	if !reflect.DeepEqual(expected, got) {
		t.Fatal("joined session fields or revisions differ from named preload")
	}
	got.UserAgent = "tablet"
	got.User.Bio = "editor"
	before, ok := chat.Sessions.Original(got)
	owner, tracked := chat.Users.Original(*got.User)
	if !ok || !tracked || before.User != nil || before.UserAgent != "laptop" || owner.Bio != "reader" ||
		!chat.Sessions.Changes(got).Changed(chat.Sessions.UserAgent) || !chat.Users.Changes(*got.User).Changed(chat.Users.Bio) {
		t.Fatal("session and user need independent original values")
	}
}

func TestRailsSessionSnapshot(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	ctx, db := t.Context(), database(t)
	browser, _ := installed(t, db)
	token := browser.cookies["session_token"].Value
	cmd := exec.CommandContext(ctx, "ruby", "-I"+root+"/activemodel/lib", "-I"+root+"/activerecord/lib", "-I"+root+"/activesupport/lib", "testdata/session.rb")
	cmd.Env = append(os.Environ(), "GRAIL_TEST_URL="+db.Config().ConnString())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var want []bool
	check(t, json.Unmarshal(out, &want))
	var got []bool
	for _, status := range []string{"active", "banned", "deactivated"} {
		_, err := db.Exec(ctx, "UPDATE users SET status=$1", status)
		check(t, err)
		row, err := chat.Resume(ctx, db, token, chat.Device{})
		if err != nil && !errors.Is(err, chat.ErrUnauthorized) {
			t.Fatal(err)
		}
		got = append(got, err == nil && row.User != nil && row.User.ID == row.UserID)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("session lookup %v, Rails %v", got, want)
	}
}

func TestSessionQueries(t *testing.T) {
	t.Parallel()
	db := database(t)
	installed(t, db)
	b := newBrowser(web.Routes(db))
	q := traceRequest(t, db, b, 0, nil)
	for _, step := range []struct {
		path     string
		form     url.Values
		status   int
		redirect string
		queries  int
	}{
		{"/session/new", nil, 200, "", 1},
		{"/session", url.Values{"email_address": {"x@example.org"}, "password": {"wrong"}}, 401, "", 2},
		{"/session", url.Values{"email_address": {"ada@example.org"}, "password": {"secret123456"}}, 302, "/", 6},
	} {
		q.count = 0
		expect(t, b.request(step.path, step.form, nil), step.status, step.redirect)
		if q.count != step.queries {
			t.Errorf("%s status %d issued %d queries, want %d", step.path, step.status, q.count, step.queries)
		}
	}
}
