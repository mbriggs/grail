package oauth_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mbriggs/grail/cache/memory"
	internaldb "github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/oauth"
	"github.com/mbriggs/grail/oauth/oauthtest"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
	_ "modernc.org/sqlite"
)

const (
	origin   = "https://shop.example"
	callback = "http://127.0.0.1:4567/callback"
	ada      = int64(1)
	grace    = int64(2)
)

var verifier = strings.Repeat("v", 43)

// site is an application with two users, an API and a clock that tests can move.
type site struct {
	t      *testing.T
	db     record.DB
	server *oauth.Server
	client *webtest.Session
	mu     sync.Mutex
	at     time.Time
	events []oauth.Event
}

func (s *site) now() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.at
}

func (s *site) wait(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.at = s.at.Add(d)
}

func (s *site) record(_ context.Context, e oauth.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, e)
}

func (s *site) kinds() (kinds []oauth.EventKind) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.events {
		kinds = append(kinds, e.Kind)
	}
	s.events = nil
	return kinds
}

var users = fstest.MapFS{"002_users.sql": {Data: []byte(`CREATE TABLE users (id bigint PRIMARY KEY, active boolean NOT NULL);
INSERT INTO users VALUES (1, true), (2, true);
---- create above / drop below ----
DROP TABLE users;`)}}

// both runs a test on each engine.
func both(t *testing.T, run func(*testing.T, *site)) {
	t.Helper()
	t.Parallel()
	t.Run("postgres", func(t *testing.T) {
		t.Parallel()
		run(t, open(t, pgdb.Wrap(internaldb.Postgres(t, users, oauth.Migrations())), nil))
	})
	t.Run("sqlite", func(t *testing.T) {
		t.Parallel()
		run(t, sqliteSite(t))
	})
}

func sqliteSite(t *testing.T) *site {
	t.Helper()
	return open(t, sqlite.Wrap(testdb.SQLite(t, users, oauth.SQLiteMigrations())), nil)
}

type orders struct{ web.Controller }

func (*orders) Filters() web.Filters[*orders] {
	return web.Filters[*orders]{
		{Before: oauth.Require[*orders]("orders.read"), Except: []string{"Create", "Destroy"}},
		{Before: oauth.Require[*orders]("orders.read", "orders.write"), Only: []string{"Create"}},
		{Before: oauth.Require[*orders]("orders.typo"), Only: []string{"Destroy"}},
	}
}

func (*orders) Index(ctx context.Context) (web.Response, error) {
	a, _ := oauth.Current(ctx)
	return web.RenderText(fmt.Sprintf("%d %s %s", a.UserID, a.ClientName, strings.Join(a.Scopes, " ")), 200), nil
}

func open(t *testing.T, db record.DB, change func(*oauth.Settings)) *site {
	t.Helper()
	s := &site{t: t, db: db, at: time.Now()}
	settings := oauth.Settings{
		DB: db, Issuer: origin, Registration: true, Limits: memory.NewCounters(1 << 10), Now: s.now, OnEvent: s.record,
		Resources: []oauth.Resource{{Path: "/api", Scopes: []oauth.Scope{{Name: "orders.read", Label: "See your orders", Default: true}, {Name: "orders.write", Label: "Change your orders"}}}},
		Active: func(ctx context.Context, db record.DB, user int64) (active bool, err error) {
			err = record.ScanRow(ctx, db, "SELECT active FROM users WHERE id=$1", []any{user}, &active)
			return active, err
		},
		Lock: func(ctx context.Context, tx record.Tx, user int64) error {
			_, err := tx.Exec(ctx, "UPDATE users SET id=id WHERE id=$1", user)
			return err
		},
	}
	if change != nil {
		change(&settings)
	}
	server, err := oauth.New(settings)
	if err != nil {
		t.Fatal(err)
	}
	s.server = server
	api, mux := http.NewServeMux(), http.NewServeMux()
	index := (*orders).Index
	web.NewRoutes(api).Resource("api/orders", web.BindActions(orders{}, web.Methods[*orders]{Show: index, Create: index, Destroy: index}))
	if slices.ContainsFunc(settings.Resources, func(r oauth.Resource) bool { return r.Path == "/api" }) {
		mux.Handle("/api/", server.Protect("/api", api))
	}
	server.Mount(mux)
	s.client = webtest.New(t, mux, origin)
	return s
}

func (s *site) send(method, path, media, body string, status int) map[string]any {
	s.t.Helper()
	r := httptest.NewRequestWithContext(s.t.Context(), method, path, strings.NewReader(body))
	if media != "" {
		r.Header.Set("Content-Type", media)
	}
	w := s.client.Do(r, status)
	got := map[string]any{}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		s.t.Fatal(err)
	}
	return got
}

func (s *site) form(path string, status int, fields url.Values) map[string]any {
	s.t.Helper()
	return s.send("POST", path, "application/x-www-form-urlencoded", fields.Encode(), status)
}

// call uses the API with a token.
func (s *site) call(method, token string, status int) *httptest.ResponseRecorder {
	s.t.Helper()
	r := httptest.NewRequestWithContext(s.t.Context(), method, "/api/orders", nil)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return s.client.Do(r, status)
}

func (s *site) registered() string {
	s.t.Helper()
	made := s.send("POST", "/oauth/register", "application/json", `{"client_name":"Laptop","redirect_uris":["http://127.0.0.1/callback","https://app.example/back?from=shop"]}`, 201)
	return text(s.t, made, "client_id")
}

func text(t *testing.T, answer map[string]any, name string) string {
	t.Helper()
	value, ok := answer[name].(string)
	if !ok || value == "" {
		t.Fatalf("no %s in %v", name, answer)
	}
	return value
}

func wants(t *testing.T, answer map[string]any, code string) {
	t.Helper()
	if answer["error"] != code {
		t.Errorf("got %v, want %s", answer, code)
	}
}

// ask is the query that a client sends its user with.
func ask(client string, changes ...string) url.Values {
	sum := sha256.Sum256([]byte(verifier))
	query := url.Values{"client_id": {client}, "redirect_uri": {callback}, "response_type": {"code"}, "scope": {"orders.read orders.write"}, "state": {"a state"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}, "resource": {origin + "/api"}}
	for i := 0; i+1 < len(changes); i += 2 {
		query.Set(changes[i], changes[i+1])
	}
	return query
}

func (s *site) approve(client string, user int64, changes ...string) string {
	s.t.Helper()
	code, err := s.tryApprove(client, user, changes...)
	if err != nil {
		s.t.Fatal(err)
	}
	return code
}

func (s *site) tryApprove(client string, user int64, changes ...string) (string, error) {
	ctx := s.t.Context()
	request, err := s.server.Authorization(ctx, ask(client, changes...))
	if err != nil {
		return "", err
	}
	answer, err := record.Transaction(ctx, s.db, func(tx record.Tx) (oauth.Answer, error) {
		return s.server.Approve(ctx, tx, request, oauth.Approval{UserID: user, Scopes: request.ScopeNames()})
	})
	if err != nil {
		return "", err
	}
	to, err := url.Parse(string(answer))
	if err != nil {
		return "", err
	}
	if q := to.Query(); q.Get("state") != "a state" || q.Get("iss") != origin {
		return "", errors.New("answered " + string(answer))
	}
	return to.Query().Get("code"), nil
}

func trade(client, code string, changes ...string) url.Values {
	form := url.Values{"grant_type": {"authorization_code"}, "client_id": {client}, "code": {code}, "redirect_uri": {callback}, "code_verifier": {verifier}}
	for i := 0; i+1 < len(changes); i += 2 {
		form.Set(changes[i], changes[i+1])
	}
	return form
}

func refresh(client, token string, changes ...string) url.Values {
	form := url.Values{"grant_type": {"refresh_token"}, "client_id": {client}, "refresh_token": {token}}
	for i := 0; i+1 < len(changes); i += 2 {
		form.Set(changes[i], changes[i+1])
	}
	return form
}

func (s *site) connect(client string, user int64, changes ...string) map[string]any {
	s.t.Helper()
	return s.form("/oauth/token", 200, trade(client, s.approve(client, user, changes...)))
}

func TestConnect(t *testing.T) {
	both(t, func(t *testing.T, s *site) {
		client := s.registered()
		tokens := s.connect(client, ada)
		if tokens["token_type"] != "Bearer" || tokens["expires_in"] != 3600.0 || tokens["scope"] != "orders.read orders.write" {
			t.Error(tokens)
		}
		access, first := text(t, tokens, "access_token"), text(t, tokens, "refresh_token")
		if got := s.call("GET", access, 200).Body.String(); got != "1 Laptop orders.read orders.write" {
			t.Error(got)
		}
		if got := s.kinds(); !slices.Equal(got, []oauth.EventKind{oauth.ClientRegistered, oauth.Approved}) {
			t.Error(got)
		}

		// A refresh takes the place of the tokens before it, and can ask for less.
		next := s.form("/oauth/token", 200, refresh(client, first, "scope", "orders.read"))
		if next["scope"] != "orders.read" {
			t.Error(next)
		}
		s.call("GET", access, 401)
		s.call("GET", text(t, next, "access_token"), 200)
		next = s.form("/oauth/token", 200, refresh(client, text(t, next, "refresh_token")))
		if next["scope"] != "orders.read orders.write" {
			t.Error("asking for less once lost the rest", next)
		}
		wants(t, s.form("/oauth/token", 400, refresh(client, text(t, next, "refresh_token"), "scope", "orders.read admin")), "invalid_scope")

		// Another computer has a connection of its own, which outlives this one.
		other := s.connect(client, ada)
		wants(t, s.form("/oauth/token", 400, refresh(client, first)), "invalid_grant")
		s.call("GET", text(t, next, "access_token"), 401)
		wants(t, s.form("/oauth/token", 400, refresh(client, text(t, next, "refresh_token"))), "invalid_grant")
		s.call("GET", text(t, other, "access_token"), 200)
		if got := s.kinds(); !slices.Equal(got, []oauth.EventKind{oauth.Approved, oauth.Reused}) {
			t.Error(got)
		}

		s.wait(time.Hour)
		s.call("GET", text(t, other, "access_token"), 401)
		s.wait(30 * 24 * time.Hour)
		wants(t, s.form("/oauth/token", 400, refresh(client, text(t, other, "refresh_token"))), "invalid_grant")
	})
}

func TestRefusedTrades(t *testing.T) {
	both(t, func(t *testing.T, s *site) {
		client, stranger := s.registered(), s.registered()
		code := s.approve(client, ada)
		for _, bad := range []struct{ field, value, code string }{
			{"code_verifier", strings.Repeat("w", 43), "invalid_grant"}, {"code_verifier", "v", "invalid_grant"}, {"redirect_uri", "http://127.0.0.1:9/callback", "invalid_grant"},
			{"client_id", stranger, "invalid_grant"}, {"client_id", "", "invalid_request"}, {"client_id", "unknown", "invalid_client"}, {"code", "nothing", "invalid_grant"}, {"code", "", "invalid_request"}, {"grant_type", "", "invalid_request"}, {"resource", origin + "/other", "invalid_target"},
			{"grant_type", "password", "unsupported_grant_type"},
		} {
			wants(t, s.form("/oauth/token", 400, trade(client, code, bad.field, bad.value)), bad.code)
		}
		twice := trade(client, code)
		twice.Add("client_id", client)
		wants(t, s.form("/oauth/token", 400, twice), "invalid_request")
		wants(t, s.form("/oauth/token?code="+code, 400, trade(client, code)), "invalid_request")
		wants(t, s.form("/oauth/token", 400, trade(client, code, "client_secret", "guess")), "invalid_client")
		basic := httptest.NewRequestWithContext(t.Context(), "POST", "/oauth/token", strings.NewReader(trade(client, code).Encode()))
		basic.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		basic.SetBasicAuth(client, "guess")
		if got := s.client.Do(basic, 401).Header().Get("WWW-Authenticate"); !strings.HasPrefix(got, "Basic ") {
			t.Error(got)
		}
		wants(t, s.send("POST", "/oauth/token", "application/json", "{}", 400), "invalid_request")
		wants(t, s.form("/oauth/token", 400, trade(client, strings.Repeat("a", 20<<10))), "invalid_request")

		// OAuth 2.1 has no redirect_uri here.
		bare := trade(client, s.approve(client, ada))
		bare.Del("redirect_uri")
		s.form("/oauth/token", 200, bare)

		// None of that used the code up. Using it twice ends the first tokens too.
		// Some libraries send an empty secret, and repeat the scopes they first asked for.
		tokens := s.form("/oauth/token", 200, trade(client, code, "client_secret", "", "scope", "orders.read admin"))
		wants(t, s.form("/oauth/token", 400, refresh(stranger, text(t, tokens, "refresh_token"))), "invalid_grant")
		s.call("GET", text(t, tokens, "access_token"), 200)
		// Without the verifier it proves nothing, so it can't end somebody's connection.
		wants(t, s.form("/oauth/token", 400, trade(client, code, "code_verifier", strings.Repeat("w", 43))), "invalid_grant")
		s.call("GET", text(t, tokens, "access_token"), 200)
		wants(t, s.form("/oauth/token", 400, trade(client, code, "resource", origin+"/other")), "invalid_grant")
		s.call("GET", text(t, tokens, "access_token"), 401)

		late := s.approve(client, ada)
		s.wait(5 * time.Minute)
		wants(t, s.form("/oauth/token", 400, trade(client, late)), "invalid_grant")
	})
}

func TestRefusedRequests(t *testing.T) {
	both(t, func(t *testing.T, s *site) {
		ctx := t.Context()
		own, err := s.server.AddClient(ctx, oauth.NewClient{Name: "Partner", Redirects: []string{"https://partner.example/back?keep=1"}, Scopes: []string{"orders.read"}})
		if err != nil {
			t.Fatal(err)
		}
		client := s.registered()
		refusal := func(query url.Values) *oauth.Refusal {
			t.Helper()
			_, err = s.server.Authorization(ctx, query)
			refused, ok := errors.AsType[*oauth.Refusal](err)
			if !ok {
				t.Fatalf("%v: %v", query, err)
			}
			return refused
		}
		for _, change := range [][2]string{
			{"client_id", "nobody"}, {"redirect_uri", "https://evil.example/back"}, {"redirect_uri", "https://app.example/back"}, {"redirect_uri", "http://127.0.0.1:4567/other"},
			{"redirect_uri", "http://localhost:4567/callback"}, {"redirect_uri", ""}, {"code_challenge", ""}, {"code_challenge_method", "plain"}, {"code_challenge_method", ""},
			{"resource", origin + "/api/"}, {"response_type", "token"}, {"response_mode", "form_post"}, {"scope", "admin"}, {"scope", " "}, {"scope", "orders.read  orders.write"}, {"scope", "orders.read\torders.write"}, {"client_id", "\x00"}, {"client_id", "\xff"},
		} {
			if got := refusal(ask(client, change[0], change[1])); got.Redirect != "" || got.Reason == "" {
				t.Errorf("%v sent a visitor to %q", change, got.Redirect)
			}
		}
		twice := ask(client)
		twice.Add("state", "b")
		if got := refusal(twice); got.Code != "invalid_request" {
			t.Error(got)
		}

		// A client that the application added hears about its own mistakes.
		got := refusal(ask(own.ID, "redirect_uri", "https://partner.example/back?keep=1", "response_type", "token"))
		to, err := url.Parse(string(got.Redirect))
		if err != nil || to.Host != "partner.example" || to.Query().Get("error") != "unsupported_response_type" || !strings.HasPrefix(to.RawQuery, "keep=1&") || to.Query().Get("state") != "a state" {
			t.Error(got.Redirect, err)
		}
		if got := refusal(ask(own.ID, "redirect_uri", "https://evil.example/")); got.Redirect != "" {
			t.Error("redirected to an address that nobody registered", got.Redirect)
		}

		request, err := s.server.Authorization(ctx, ask(own.ID, "redirect_uri", "https://partner.example/back?keep=1"))
		if err != nil || !slices.Equal(request.ScopeNames(), []string{"orders.read"}) || request.Host() != "partner.example" || request.Local() {
			t.Fatal("a client went past its own scopes", request.ScopeNames(), err)
		}
		if answer := string(s.server.Deny(ctx, request, ada)); !strings.Contains(answer, "error=access_denied") {
			t.Error(answer)
		}
		plain, err := s.server.Authorization(ctx, ask(client, "scope", "", "resource", ""))
		if err != nil || !slices.Equal(plain.ScopeNames(), []string{"orders.read"}) || !plain.Local() {
			t.Error("defaults", plain.ScopeNames(), err)
		}
		for name, approval := range map[string]oauth.Approval{"nothing": {UserID: ada}, "unasked": {UserID: ada, Scopes: []string{"orders.write"}}, "nobody": {Scopes: []string{"orders.read"}}} {
			if err := s.db.Transaction(ctx, func(tx record.Tx) error {
				_, err := s.server.Approve(ctx, tx, plain, approval)
				return err
			}); err == nil {
				t.Error("approved", name)
			}
		}
	})
}

// Whichever of two requests is first, a code or token that was stolen leaves nothing.
func TestRacingTrades(t *testing.T) {
	both(t, func(t *testing.T, s *site) {
		ctx, client := t.Context(), s.registered()
		live := func() int {
			list, err := s.server.Connections(ctx, ada)
			if err != nil {
				t.Fatal(err)
			}
			return len(list)
		}
		attempt := func(form url.Values) error { _, err := s.server.Trade(ctx, form); return err }
		race := func(name string, left int, first, second func() error) {
			t.Helper()
			var group sync.WaitGroup
			errs := make([]error, 2)
			group.Go(func() { errs[0] = first() })
			group.Go(func() { errs[1] = second() })
			group.Wait()
			for _, err := range errs {
				if _, refused := errors.AsType[*oauth.Error](err); err != nil && !refused {
					t.Fatal(name, err)
				}
			}
			if n := live(); n != left {
				t.Fatalf("%s left %d connections", name, n)
			}
		}
		for range 8 {
			form := trade(client, s.approve(client, ada))
			race("two codes", 0, func() error { return attempt(form) }, func() error { return attempt(form) })
			made := func() string {
				form := trade(client, s.approve(client, ada)) //nolint:contextcheck // The site has the test's context.
				tokens, err := s.server.Trade(ctx, form)
				if err != nil {
					t.Fatal(err)
				}
				return tokens.Refresh
			}
			token := made()
			race("two refreshes", 1, func() error { return attempt(refresh(client, token)) }, func() error { return attempt(refresh(client, token)) })
			if _, err := s.server.Disconnect(ctx, ada, client); err != nil {
				t.Fatal(err)
			}
			token = made()
			race("refresh and revoke", 0, func() error { return attempt(refresh(client, token)) }, func() error { return s.server.Revoke(ctx, url.Values{"client_id": {client}, "token": {token}}) })
			token = made()
			race("refresh and disconnect", 0, func() error { return attempt(refresh(client, token)) }, func() error { _, err := s.server.Disconnect(ctx, ada, client); return err })
			token = made()
			race("refresh and password change", 0, func() error { return attempt(refresh(client, token)) }, func() error { return s.changePassword(ctx, ada) })
		}
	})
}

// changePassword does what an application does: its own write first, then this.
func (s *site) changePassword(ctx context.Context, user int64) error {
	return s.db.Transaction(ctx, func(tx record.Tx) error {
		if _, err := tx.Exec(ctx, "UPDATE users SET active=active WHERE id=$1", user); err != nil {
			return err
		}
		_, err := oauth.DisconnectUser(ctx, tx, user)
		return err
	})
}

// An approval holds the user's row, so a password change waits for it and then ends it.
func TestApprovalAgainstPasswordChange(t *testing.T) {
	both(t, func(t *testing.T, s *site) {
		ctx, client := t.Context(), s.registered()
		request, err := s.server.Authorization(ctx, ask(client))
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		if err := s.db.Transaction(ctx, func(tx record.Tx) error {
			if _, err := s.server.Approve(ctx, tx, request, oauth.Approval{UserID: ada, Scopes: []string{"orders.read"}}); err != nil {
				return err
			}
			go func(ctx context.Context) { done <- s.changePassword(ctx, ada) }(ctx)
			select {
			case err := <-done:
				return fmt.Errorf("the change didn't wait: %w", err)
			case <-time.After(100 * time.Millisecond):
				return nil
			}
		}); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if _, err := s.server.Disconnect(ctx, ada, client); !errors.Is(err, sql.ErrNoRows) {
			t.Error("an approval survived the change", err)
		}
	})
}

func TestAccessEnds(t *testing.T) {
	both(t, func(t *testing.T, s *site) {
		ctx, client, other := t.Context(), s.registered(), s.registered()
		mine, second, hers, another := s.connect(client, ada), s.connect(client, ada, "scope", "orders.read"), s.connect(client, grace), s.connect(other, ada)
		pending := s.approve(client, ada)
		s.call("GET", text(t, second, "access_token"), 200)
		list, err := s.server.Connections(ctx, ada)
		if err != nil || len(list) != 2 || list[0].Client.ID != client || len(list[0].Scopes) != 2 || list[0].UsedAt.IsZero() ||
			!slices.Equal(list[0].Client.Hosts(), []string{"127.0.0.1 (this computer)", "app.example"}) {
			t.Fatalf("%+v %v", list, err)
		}
		if fresh := s.approve(other, grace); fresh == "" {
			t.Fatal("no code")
		} else if list, err := s.server.Connections(ctx, grace); err != nil || len(list) != 2 {
			t.Errorf("left out a new approval: %+v %v", list, err)
		}
		if _, err := s.server.Disconnect(ctx, ada, client); err != nil {
			t.Fatal(err)
		}
		s.call("GET", text(t, mine, "access_token"), 401)
		s.call("GET", text(t, second, "access_token"), 401)
		s.call("GET", text(t, hers, "access_token"), 200)
		s.call("GET", text(t, another, "access_token"), 200)
		wants(t, s.form("/oauth/token", 400, trade(client, pending)), "invalid_grant")
		if _, err := s.server.Disconnect(ctx, ada, client); !errors.Is(err, sql.ErrNoRows) {
			t.Error(err)
		}

		// An inactive user has no apps, even without a call to DisconnectUser.
		if _, err := s.db.Exec(ctx, "UPDATE users SET active=$1 WHERE id=$2", false, grace); err != nil {
			t.Fatal(err)
		}
		s.call("GET", text(t, hers, "access_token"), 401)
		wants(t, s.form("/oauth/token", 400, refresh(client, text(t, hers, "refresh_token"))), "invalid_grant")
		if _, err := s.tryApprove(client, grace); !errors.Is(err, oauth.ErrInactive) {
			t.Error(err)
		}
		if _, err := s.server.Disconnect(ctx, ada, "\x00"); !errors.Is(err, sql.ErrNoRows) {
			t.Error(err)
		}
		if err := s.changePassword(ctx, ada); err != nil {
			t.Fatal(err)
		}
		s.call("GET", text(t, another, "access_token"), 401)
	})
}

// A client that never got the reply to a refresh asks again. That has to work, without
// letting a copied token go unnoticed.
func TestLostReply(t *testing.T) {
	both(t, func(t *testing.T, s *site) {
		client := s.registered()
		connect := func() string { t.Helper(); return text(t, s.connect(client, ada), "refresh_token") }
		again := func(token string, status int) map[string]any {
			t.Helper()
			return s.form("/oauth/token", status, refresh(client, token))
		}
		// Two windows refresh together, or the first reply got lost.
		first := connect()
		one := again(first, 200)
		s.call("GET", text(t, one, "access_token"), 200)
		s.wait(59 * time.Second)
		two := again(first, 200)
		s.call("GET", text(t, one, "access_token"), 200)
		s.call("GET", text(t, two, "access_token"), 200)
		// If the second was a thief, the client's next refresh stops its tokens, and the
		// thief's ends the connection.
		mine := again(text(t, one, "refresh_token"), 200)
		s.call("GET", text(t, two, "access_token"), 401)
		again(text(t, two, "refresh_token"), 400)
		s.call("GET", text(t, mine, "access_token"), 401)

		// Once a new token is refreshed, the old one is too old.
		first = connect()
		next := again(text(t, again(first, 200), "refresh_token"), 200)
		again(first, 400)
		s.call("GET", text(t, next, "access_token"), 401)

		// Later retries don't earn more time.
		first = connect()
		again(first, 200)
		s.wait(30 * time.Second)
		next = again(first, 200)
		s.wait(30 * time.Second)
		again(first, 400)
		s.call("GET", text(t, next, "access_token"), 401)
	})
}

// An application logs these, or shows them if it trades tokens itself.
func TestErrorText(t *testing.T) {
	both(t, func(t *testing.T, s *site) {
		client := s.registered()
		_, err := s.server.Trade(t.Context(), refresh(client, "unknown"))
		if err == nil || err.Error() != "invalid_grant: The grant is unknown, expired or revoked." {
			t.Error(err)
		}
		_, err = s.server.Authorization(t.Context(), ask("unknown"))
		var refusal *oauth.Refusal
		if !errors.As(err, &refusal) || refusal.Reason == "" || err.Error() != refusal.Reason {
			t.Error(err)
		}
	})
}

func TestRevoke(t *testing.T) {
	both(t, func(t *testing.T, s *site) {
		client, stranger := s.registered(), s.registered()
		tokens := s.connect(client, ada)
		access, token := text(t, tokens, "access_token"), text(t, tokens, "refresh_token")
		give := func(who, token string) {
			t.Helper()
			s.form("/oauth/revoke", 200, url.Values{"client_id": {who}, "token": {token}})
		}
		for _, form := range []url.Values{{"token": {token}}, {"client_id": {client}}, {"client_id": {client}, "token": {token, access}}} {
			wants(t, s.form("/oauth/revoke", 400, form), "invalid_request")
		}
		give(stranger, token)
		give(client, "unknown")
		wants(t, s.form("/oauth/revoke", 400, url.Values{"client_id": {"\x00"}, "token": {token}}), "invalid_client")
		// Some clients send their access token along.
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/oauth/revoke", strings.NewReader(url.Values{"client_id": {client}, "token": {"unknown"}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Authorization", "Bearer "+access)
		s.client.Do(r, 200)
		s.call("GET", access, 200)
		give(client, access)
		s.call("GET", access, 401)
		tokens = s.form("/oauth/token", 200, refresh(client, token))
		give(client, token) // Already used, so this ends what replaced it.
		s.call("GET", text(t, tokens, "access_token"), 401)
		wants(t, s.form("/oauth/token", 400, refresh(client, text(t, tokens, "refresh_token"))), "invalid_grant")
	})
}

func TestProtect(t *testing.T) {
	both(t, func(t *testing.T, s *site) {
		says := func(w *httptest.ResponseRecorder, want ...string) {
			t.Helper()
			for _, part := range want {
				if got := w.Header().Get("WWW-Authenticate"); !strings.Contains(got, part) {
					t.Errorf("%q lacks %q", got, part)
				}
			}
		}
		says(s.call("GET", "", 401), `Bearer resource_metadata="https://shop.example/.well-known/oauth-protected-resource/api"`, `scope="orders.read"`)
		says(s.call("GET", "wrong", 401), `error="invalid_token"`)
		token := oauthtest.Token(t, s.server, s.db, "/api", ada, "orders.read")
		s.call("GET", token, 200)
		// The answer names every scope that the action needs.
		says(s.call("POST", token, 403), `error="insufficient_scope"`, `scope="orders.read orders.write"`)
		s.call("DELETE", token, 500)

		for _, change := range []func(*http.Request){
			func(r *http.Request) { r.URL.RawQuery = "access%5Ftoken=" + token },
			func(r *http.Request) {
				r.Header.Add("Authorization", "Bearer "+token)
				r.Header.Add("Authorization", "Bearer "+token)
			},
		} {
			r := httptest.NewRequestWithContext(t.Context(), "GET", "/api/orders", nil)
			change(r)
			s.client.Do(r, 400)
		}
		named := httptest.NewRequestWithContext(t.Context(), "GET", "/api/orders?has_access_token=no", nil)
		named.Header.Set("Authorization", "Bearer "+token)
		s.client.Do(named, 200)
		basic := httptest.NewRequestWithContext(t.Context(), "GET", "/api/orders", nil)
		basic.SetBasicAuth("ada", token)
		s.client.Do(basic, 401)
		// A path without a route still needs a token.
		s.client.Get("/api/nothing", 401)
	})
}

func TestRegister(t *testing.T) {
	both(t, func(t *testing.T, s *site) {
		send := func(body string, status int) map[string]any {
			t.Helper()
			return s.send("POST", "/oauth/register", "application/json", body, status)
		}
		made := send(`{"client_name":" \u202e ","redirect_uris":["https://app.example/back"],"token_endpoint_auth_method":"client_secret_basic"}`, 201)
		if made["client_name"] != "Unnamed app" || made["token_endpoint_auth_method"] != "none" || made["client_secret"] != nil {
			t.Error(made)
		}
		for _, redirect := range []string{"http://evil.example/", "https://user@app.example/", "https://app.example/#x", "javascript:alert(1)", "app:/callback", "https://app.example/a b",
			"https:///x", "", "https://app..example/", "https://app.example:/", "https://app.example:99999/", "http://127.0.0.1:0/", "https://app.example/?state=1", "https://app.example/?a=1;b=2", "https://app.example/" + strings.Repeat("a", 500)} {
			wants(t, s.send("POST", "/oauth/register", "application/json", `{"redirect_uris":["`+redirect+`"]}`, 400), "invalid_redirect_uri")
		}
		for _, bad := range []string{`{"redirect_uris":["https://app.example/"],"grant_types":["client_credentials"]}`, `{"redirect_uris":["https://app.example/"],"client_name":"` + strings.Repeat("a", 101) + `"}`, `[]`,
			`{"redirect_uris":["https://app.example/"],"response_types":["token"]}`} {
			wants(t, send(bad, 400), "invalid_client_metadata")
		}
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/oauth/register", strings.NewReader("{}"))
		if got := s.client.Do(r, 429).Header().Get("Retry-After"); got != "3600" {
			t.Error("retry after", got)
		}
	})
}

func TestSweep(t *testing.T) {
	both(t, func(t *testing.T, s *site) {
		ctx := t.Context()
		if _, err := s.server.AddClient(ctx, oauth.NewClient{Name: "Partner", Redirects: []string{"https://partner.example/"}}); err != nil {
			t.Fatal(err)
		}
		client := s.registered()
		s.registered() // Never approved.
		sweep := func(want int64) {
			t.Helper()
			if n, more, err := oauth.SweepAt(ctx, s.db, s.now().Unix()); err != nil || n != want || more {
				t.Errorf("swept %d, want %d (%v)", n, want, err)
			}
		}
		if n, more, err := oauth.Sweep(s.db)(ctx); err != nil || n != 0 || more {
			t.Error(n, more, err)
		}
		first := s.connect(client, ada)
		next := s.form("/oauth/token", 200, refresh(client, text(t, first, "refresh_token")))
		sweep(0)
		s.wait(25 * time.Hour)
		sweep(1)
		// A used token is still recognized, long after it was used.
		s.wait(20 * 24 * time.Hour)
		next = s.form("/oauth/token", 200, refresh(client, text(t, next, "refresh_token")))
		sweep(0)
		wants(t, s.form("/oauth/token", 400, refresh(client, text(t, first, "refresh_token"))), "invalid_grant")
		s.call("GET", text(t, next, "access_token"), 401)
		s.wait(25 * time.Hour)
		// The connection takes its tokens along, and then its client goes.
		if n, _, err := oauth.SweepAt(ctx, s.db, s.now().Unix()); err != nil || n != 2 {
			t.Errorf("swept %d (%v)", n, err)
		}
		if _, err := s.server.Authorization(ctx, ask(client)); err == nil {
			t.Error("kept a client that nobody uses")
		}
	})
}

// Request tests often run in one transaction that rolls back. Everything but the events
// works there.
func TestBorrowedTransaction(t *testing.T) {
	t.Parallel()
	tx, err := internaldb.Postgres(t, users, oauth.Migrations()).Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := tx.Rollback(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	}()
	s := open(t, pgdb.WrapTx(tx), nil)
	client := s.registered()
	tokens := s.connect(client, ada)
	s.call("GET", text(t, tokens, "access_token"), 200)
	s.form("/oauth/revoke", 200, url.Values{"client_id": {client}, "token": {text(t, tokens, "refresh_token")}})
	s.call("GET", text(t, tokens, "access_token"), 401)
	if got := s.kinds(); !slices.Equal(got, []oauth.EventKind{oauth.ClientRegistered}) {
		t.Error("announced what may never commit", got)
	}
}

// Cleanup can take an approval that nobody used while a password change is reading it.
func TestDisconnectAgainstSweep(t *testing.T) {
	both(t, func(t *testing.T, s *site) {
		ctx := t.Context()
		added, err := s.server.AddClient(ctx, oauth.NewClient{Name: "Laptop", Redirects: []string{"http://127.0.0.1/callback"}})
		if err != nil {
			t.Fatal(err)
		}
		client := added.ID
		for range 40 {
			for range 3 {
				s.approve(client, ada)
			}
			var group sync.WaitGroup
			var swept, changed error
			group.Go(func() { _, _, swept = oauth.SweepAt(ctx, s.db, s.now().Add(25*time.Hour).Unix()) })
			group.Go(func() { changed = s.changePassword(ctx, ada) })
			group.Wait()
			if swept != nil || changed != nil {
				t.Fatal(swept, changed)
			}
		}
	})
}

// A password change holds a user's connections one by one. Cleanup that waited for them
// while holding others would deadlock.
func TestSweepWaitsForNobody(t *testing.T) {
	t.Parallel()
	s := open(t, pgdb.Wrap(internaldb.Postgres(t, users, oauth.Migrations())), nil)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	client := s.registered()
	for range 3 {
		s.approve(client, ada)
	}
	later := s.now().Add(25 * time.Hour).Unix()
	sweep := func(want int64) {
		t.Helper()
		if n, more, err := oauth.SweepAt(ctx, s.db, later); err != nil || n != want || more {
			t.Fatalf("swept %d, want %d (%v)", n, want, err)
		}
	}
	if err := s.db.Transaction(ctx, func(tx record.Tx) error {
		if _, err := tx.Exec(ctx, "UPDATE grail_oauth.connections SET used_at=used_at WHERE id=(SELECT min(id) FROM grail_oauth.connections)"); err != nil {
			return err
		}
		sweep(2)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sweep(2) // The connection it left, then the client.
}

// Two resources can use one name for different things.
func TestScopesOfEachResource(t *testing.T) {
	t.Parallel()
	db := sqlite.Wrap(testdb.SQLite(t, users, oauth.SQLiteMigrations()))
	s := open(t, db, func(settings *oauth.Settings) {
		settings.Resources = append(settings.Resources, oauth.Resource{Path: "/mcp", Scopes: []oauth.Scope{{Name: "orders.read", Label: "Read orders in a chat"}}})
	})
	client := s.registered()
	s.connect(client, ada, "scope", "orders.read")
	s.connect(client, ada, "scope", "orders.read")
	list, err := s.server.Connections(t.Context(), ada)
	if err != nil || len(list) != 1 || len(list[0].Scopes) != 1 || list[0].Scopes[0].Label != "See your orders" {
		t.Errorf("%+v %v", list, err)
	}
	// A client that names no resource gets the first.
	if got := s.send("GET", "/.well-known/oauth-protected-resource", "", "", 200); got["resource"] != origin+"/api" {
		t.Error(got)
	}
}

// Forbid speaks for a handler of the application's own.
func TestForbid(t *testing.T) {
	t.Parallel()
	db := sqlite.Wrap(testdb.SQLite(t, users, oauth.SQLiteMigrations()))
	s := open(t, db, nil)
	token := oauthtest.Token(t, s.server, db, "/api", ada, "orders.read")
	for scope, want := range map[string]int{"orders.write": 403, "unknown": 418} {
		h := s.server.Protect("/api", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !oauth.Forbid(w, r, "orders.read", scope) {
				w.WriteHeader(http.StatusTeapot)
			}
		}))
		r, w := httptest.NewRequestWithContext(t.Context(), "POST", "/api/orders", nil), httptest.NewRecorder()
		r.Header.Set("Authorization", "Bearer "+token)
		h.ServeHTTP(w, r)
		asks := strings.Contains(w.Header().Get("WWW-Authenticate"), `error="insufficient_scope"`) && strings.Contains(w.Header().Get("WWW-Authenticate"), "orders.write")
		if w.Code != want || asks != (want == 403) {
			t.Error(scope, w.Code, w.Header())
		}
	}
	// Without Protect there is no resource to ask for.
	w := httptest.NewRecorder()
	if oauth.Forbid(w, httptest.NewRequestWithContext(t.Context(), "POST", "/", nil), "orders.write") {
		t.Error("answered a request that had no access")
	}
}

func TestMetadata(t *testing.T) {
	t.Parallel()
	db := sqlite.Wrap(testdb.SQLite(t, users, oauth.SQLiteMigrations()))
	s := open(t, db, func(settings *oauth.Settings) { settings.Registration, settings.AuthorizePath = false, "/connect" })
	for _, path := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/api"} {
		if got := s.send("GET", path, "", "", 200); got["resource"] != origin+"/api" {
			t.Error(got)
		}
	}
	got := s.send("GET", "/.well-known/oauth-authorization-server", "", "", 200)
	if got["issuer"] != origin || got["authorization_endpoint"] != origin+"/connect" || got["registration_endpoint"] != nil || got["authorization_response_iss_parameter_supported"] != true {
		t.Error(got)
	}
	s.client.Do(httptest.NewRequestWithContext(t.Context(), "POST", "/oauth/register", nil), 404)
	if _, err := s.server.AddClient(t.Context(), oauth.NewClient{Name: "Tool", Redirects: []string{"http://localhost/"}, Trusted: true, Confidential: true}); err == nil {
		t.Error("trusted a program that anyone on the computer can pose as")
	}
	if _, err := s.server.AddClient(t.Context(), oauth.NewClient{Name: "Tool", Redirects: []string{"https://tool.example/"}, Scopes: []string{"typo"}}); err == nil {
		t.Error("took a scope that isn't declared")
	}
}

func TestSettings(t *testing.T) {
	t.Parallel()
	db := sqlite.Wrap(testdb.SQLite(t, users))
	scopes := []oauth.Scope{{Name: "read", Label: "Read"}}
	good := func() oauth.Settings {
		return oauth.Settings{DB: db, Issuer: origin, Limits: memory.NewCounters(9), Resources: []oauth.Resource{{Path: "/api", Scopes: scopes}},
			Active: func(context.Context, record.DB, int64) (bool, error) { return true, nil }, Lock: func(context.Context, record.Tx, int64) error { return nil }}
	}
	if _, err := oauth.New(good()); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*oauth.Settings){
		"no lock": func(s *oauth.Settings) { s.Lock = nil }, "path in the issuer": func(s *oauth.Settings) { s.Issuer += "/" }, "http": func(s *oauth.Settings) { s.Issuer = "http://shop.example" },
		"no resource": func(s *oauth.Settings) { s.Resources = nil }, "bad path": func(s *oauth.Settings) { s.Resources[0].Path = "api" },
		"no scopes": func(s *oauth.Settings) { s.Resources[0].Scopes = nil }, "quoted scope": func(s *oauth.Settings) { s.Resources[0].Scopes = []oauth.Scope{{Name: `a"b`, Label: "x"}} },
		"short refresh": func(s *oauth.Settings) { s.RefreshLife = time.Minute },
	} {
		s := good()
		change(&s)
		if _, err := oauth.New(s); err == nil {
			t.Error("accepted", name)
		}
	}
}

func TestAnswer(t *testing.T) {
	t.Parallel()
	w := httptest.NewRecorder()
	var respond web.Response = oauth.Answer("https://app.example/back?code=1").Respond
	if err := respond(w); err != nil || w.Code != 303 || w.Header().Get("Location") != "https://app.example/back?code=1" || w.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Error(w, err)
	}
}
