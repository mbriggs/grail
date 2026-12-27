package oauth_test

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/cache/memory"
	internaldb "github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/oauth"
	"github.com/mbriggs/grail/oauth/oauthtest"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

// machines adds a resource for programs, and lets services check tokens.
func machines(s *oauth.Settings) {
	s.Introspection = true
	s.Resources = append(s.Resources, oauth.Resource{Path: "/machine", Machines: true, Scopes: []oauth.Scope{{Name: "orders.export"}, {Name: "stock.write"}}})
}

func bothWith(t *testing.T, change func(*oauth.Settings), run func(*testing.T, *site)) {
	t.Helper()
	t.Parallel()
	t.Run("postgres", func(t *testing.T) {
		t.Parallel()
		run(t, open(t, pgdb.Wrap(internaldb.Postgres(t, users, oauth.Migrations())), change))
	})
	t.Run("sqlite", func(t *testing.T) {
		t.Parallel()
		run(t, open(t, sqlite.Wrap(testdb.SQLite(t, users, oauth.SQLiteMigrations())), change))
	})
}

func (s *site) add(c oauth.NewClient) (id, secret string) {
	s.t.Helper()
	client, err := s.server.AddClient(s.t.Context(), c)
	if err != nil {
		s.t.Fatal(err)
	}
	return client.ID, s.replace(client.ID, 0)
}

func (s *site) replace(client string, keep time.Duration) string {
	s.t.Helper()
	secret, err := s.server.ReplaceSecret(s.t.Context(), client, keep)
	if err != nil {
		s.t.Fatal(err)
	}
	return secret
}

func decoded(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	got := map[string]any{}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

// basic signs in with the header.
func (s *site) basic(path, id, secret string, status int, fields url.Values) (map[string]any, http.Header) {
	s.t.Helper()
	r := httptest.NewRequestWithContext(s.t.Context(), "POST", path, strings.NewReader(fields.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.SetBasicAuth(url.QueryEscape(id), url.QueryEscape(secret))
	w := s.client.Do(r, status)
	return decoded(s.t, w), w.Header()
}

func ownTokens(changes ...string) url.Values {
	form := url.Values{"grant_type": {"client_credentials"}}
	for i := 0; i+1 < len(changes); i += 2 {
		form.Set(changes[i], changes[i+1])
	}
	return form
}

func TestSecrets(t *testing.T) {
	both(t, func(t *testing.T, s *site) {
		confidential := oauth.NewClient{Name: "Billing", Redirects: []string{callback}, Confidential: true}
		made, err := s.server.AddClient(t.Context(), confidential)
		if err != nil || !made.Confidential {
			t.Fatal(made, err)
		}
		client := made.ID
		code := s.approve(client, ada)
		wants(t, s.form("/oauth/token", 400, trade(client, code, "client_secret", "")), "invalid_client")
		first := s.replace(client, 0)
		public := s.registered()

		// The header and the form both work, but not at once, and say what went wrong.
		wants(t, s.form("/oauth/token", 400, trade(client, code)), "invalid_client")
		wants(t, s.form("/oauth/token", 400, trade(client, code, "client_secret", "guess")), "invalid_client")
		wants(t, s.form("/oauth/token", 400, trade(public, code, "client_secret", first)), "invalid_client")
		wrong, header := s.basic("/oauth/token", client, "guess", 401, trade(client, code))
		if wants(t, wrong, "invalid_client"); header.Get("WWW-Authenticate") != `Basic realm="oauth"` {
			t.Error(header)
		}
		twice, _ := s.basic("/oauth/token", client, first, 400, trade(client, code, "client_secret", first))
		wants(t, twice, "invalid_request")
		other, _ := s.basic("/oauth/token", client, first, 400, trade(public, code))
		wants(t, other, "invalid_request")
		stolen, header := s.basic("/oauth/token", public, "", 400, trade(public, code))
		if wants(t, stolen, "invalid_grant"); header.Get("WWW-Authenticate") != "" {
			t.Error("asked a client to sign in that had", header)
		}
		for _, headers := range [][]string{{"Digest x"}, {"Basic !"}, {"Basic " + "bm9jb2xvbg=="}, {"Basic JXo6eA=="}} {
			r := httptest.NewRequestWithContext(t.Context(), "POST", "/oauth/token", strings.NewReader(trade(client, code, "client_secret", first).Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.Header["Authorization"] = headers
			wants(t, decoded(t, s.client.Do(r, 401)), "invalid_client")
		}
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/oauth/token", strings.NewReader(trade(client, code).Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header["Authorization"] = []string{"Basic eDp5", "Basic eDp5"}
		wants(t, decoded(t, s.client.Do(r, 400)), "invalid_request")

		tokens, _ := s.basic("/oauth/token", client, first, 200, trade(client, code))
		token := text(t, tokens, "refresh_token")

		// The old secret works for as long as it's kept, and replacing it again never
		// keeps it for longer.
		second := s.replace(client, time.Hour)
		tokens = s.form("/oauth/token", 200, refresh(client, token, "client_secret", first))
		token = text(t, tokens, "refresh_token")
		s.wait(30 * time.Minute)
		third := s.replace(client, 24*time.Hour)
		wants(t, s.form("/oauth/token", 400, refresh(client, token, "client_secret", first)), "invalid_client")
		tokens = s.form("/oauth/token", 200, refresh(client, token, "client_secret", second))
		token = text(t, tokens, "refresh_token")
		last := s.replace(client, 0)
		for _, old := range []string{second, third} {
			wants(t, s.form("/oauth/token", 400, refresh(client, token, "client_secret", old)), "invalid_client")
		}
		wants(t, s.form("/oauth/revoke", 400, url.Values{"client_id": {client}, "token": {token}}), "invalid_client")
		s.call("GET", text(t, tokens, "access_token"), 200)
		if answer, _ := s.basic("/oauth/revoke", client, last, 200, url.Values{"token": {token}}); len(answer) != 0 {
			t.Error(answer)
		}
		s.call("GET", text(t, tokens, "access_token"), 401)

		if kinds := s.kinds(); !slices.Contains(kinds, oauth.SecretReplaced) {
			t.Error(kinds)
		}
		if _, err := s.server.ReplaceSecret(t.Context(), public, 0); err == nil {
			t.Error("gave a secret to a client that can't keep one")
		}
		if _, err := s.server.ReplaceSecret(t.Context(), strings.Repeat("x", 43), 0); !errors.Is(err, sql.ErrNoRows) {
			t.Error(err)
		}
		if _, err := s.server.ReplaceSecret(t.Context(), client, -time.Second); err == nil {
			t.Error("kept a secret for less than no time")
		}
	})
}

// However many replace it at once, one secret is current.
func TestRacingSecrets(t *testing.T) {
	both(t, func(t *testing.T, s *site) {
		client, _ := s.add(oauth.NewClient{Name: "Billing", Redirects: []string{callback}, Confidential: true})
		var group sync.WaitGroup
		for range 6 {
			group.Go(func() {
				if _, err := s.server.ReplaceSecret(t.Context(), client, 0); err != nil {
					t.Error(err)
				}
			})
		}
		group.Wait()
		if n := s.count("client_secrets"); n != 1 {
			t.Fatal(n)
		}
	})
}

func (s *site) count(table string) (n int) {
	s.t.Helper()
	name := "grail_oauth." + table
	if s.db.Dialect() == arel.SQLite {
		name = "grail_oauth_" + table
	}
	if err := record.ScanRow(s.t.Context(), s.db, "SELECT count(*) FROM "+name, nil, &n); err != nil {
		s.t.Fatal(err)
	}
	return n
}

func TestMachines(t *testing.T) {
	bothWith(t, machines, func(t *testing.T, s *site) {
		client, secret := s.add(oauth.NewClient{Name: "Nightly export", Machine: true, Scopes: []string{"orders.export"}})
		person := s.registered()
		made, _ := s.basic("/oauth/token", client, secret, 200, ownTokens())
		if _, has := made["refresh_token"]; has || made["scope"] != "orders.export" || made["token_type"] != "Bearer" {
			t.Fatal(made)
		}
		token := text(t, made, "access_token")
		a, err := s.server.Authenticate(t.Context(), "/machine", token)
		if err != nil || a.UserID != 0 || a.ConnectionID != 0 || a.ClientName != "Nightly export" || !a.Allows("orders.export") {
			t.Fatal(a, err)
		}
		// Neither kind of token works where the other does.
		s.call("GET", token, 401)
		personal := text(t, s.connect(person, ada), "access_token")
		if _, err := s.server.Authenticate(t.Context(), "/machine", personal); !errors.Is(err, oauth.ErrToken) {
			t.Error(err)
		}

		for want, changes := range map[string][]string{
			"invalid_scope":  {"scope", "orders.export stock.write"},
			"invalid_target": {"resource", origin + "/api"},
		} {
			refused, _ := s.basic("/oauth/token", client, secret, 400, ownTokens(changes...))
			wants(t, refused, want)
		}
		wants(t, s.form("/oauth/token", 400, ownTokens("client_id", client)), "invalid_client")
		wants(t, s.form("/oauth/token", 400, ownTokens("client_id", person)), "unauthorized_client")
		var refusal *oauth.Refusal
		if _, err := s.server.Authorization(t.Context(), ask(client)); !errors.As(err, &refusal) {
			t.Error("a program asked a user", err)
		}
		if _, err := s.server.Authorization(t.Context(), ask(person, "resource", origin+"/machine", "scope", "orders.export")); !errors.As(err, &refusal) || refusal.Code != "invalid_target" {
			t.Error("a user was asked for a program's resource", err)
		}

		s.basic("/oauth/revoke", client, secret, 200, url.Values{"token": {token}})
		if _, err := s.server.Authenticate(t.Context(), "/machine", token); !errors.Is(err, oauth.ErrToken) {
			t.Error("still works after its client ended it", err)
		}
		oauthtest.MachineToken(t, s.server, "/machine", "stock.write")
	})
}

func TestIntrospection(t *testing.T) {
	bothWith(t, machines, func(t *testing.T, s *site) {
		service, secret := s.add(oauth.NewClient{Name: "Search", Introspects: []string{"/api"}})
		program, own := s.add(oauth.NewClient{Name: "Export", Machine: true, Scopes: []string{"orders.export"}, Introspects: []string{"/machine"}})
		client := s.registered()
		tokens := s.connect(client, ada)
		access := text(t, tokens, "access_token")
		look := func(id, secret, token string) map[string]any {
			t.Helper()
			about, _ := s.basic("/oauth/introspect", id, secret, 200, url.Values{"token": {token}, "token_type_hint": {"refresh_token"}})
			return about
		}
		about := look(service, secret, access)
		if about["active"] != true || about["sub"] != "1" || about["client_id"] != client || about["aud"] != origin+"/api" || about["iss"] != origin ||
			about["scope"] != "orders.read orders.write" || about["token_type"] != "Bearer" || about["exp"].(float64)-about["iat"].(float64) != 3600 {
			t.Fatal(about)
		}
		made, _ := s.basic("/oauth/token", program, own, 200, ownTokens())
		machine := text(t, made, "access_token")
		about = look(program, own, machine)
		if _, has := about["sub"]; has || about["active"] != true {
			t.Fatal(about)
		}
		quiet := func(name, id, secret, token string) {
			t.Helper()
			if about := look(id, secret, token); len(about) != 1 || about["active"] != false {
				t.Error(name, about)
			}
		}
		quiet("another resource", service, secret, machine)
		quiet("refresh token", service, secret, text(t, tokens, "refresh_token"))
		quiet("unknown", service, secret, "unknown")
		if _, err := s.db.Exec(t.Context(), "UPDATE users SET active=false WHERE id=1"); err != nil {
			t.Fatal(err)
		}
		quiet("disabled user", service, secret, access)
		if _, err := s.db.Exec(t.Context(), "UPDATE users SET active=true WHERE id=1"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.server.Disconnect(t.Context(), ada, client); err != nil {
			t.Fatal(err)
		}
		quiet("disconnected", service, secret, access)
		s.wait(time.Hour)
		quiet("expired", program, own, machine)

		wants(t, s.form("/oauth/introspect", 400, url.Values{"client_id": {client}, "token": {access}}), "unauthorized_client")
		wants(t, s.form("/oauth/introspect", 401, url.Values{"client_id": {service}, "client_secret": {"guess"}, "token": {access}}), "invalid_client")
		none, _ := s.basic("/oauth/introspect", service, secret, 400, url.Values{})
		wants(t, none, "invalid_request")
		// Someone who guesses has to wait, even if they get it right. The service doesn't.
		from := func(address, secret string, status int) {
			t.Helper()
			r := httptest.NewRequestWithContext(t.Context(), "POST", "/oauth/introspect", strings.NewReader(url.Values{"token": {access}}.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.SetBasicAuth(service, secret)
			r.RemoteAddr = address + ":1234"
			if w := s.client.Do(r, status); status == 429 && w.Header().Get("Retry-After") != "60" {
				t.Error(w.Header())
			}
		}
		for range 60 {
			from("203.0.113.9", "guess", 401)
		}
		from("203.0.113.9", secret, 429)
		from("203.0.113.10", secret, 200)
	})
}

// A deployment can give a resource to programs that users had allowed before.
func TestResourceForMachinesInstead(t *testing.T) {
	both(t, func(t *testing.T, s *site) {
		client := s.registered()
		tokens, code := s.connect(client, ada), s.approve(client, ada)
		for name, active := range map[string]func(context.Context, record.DB, int64) (bool, error){
			"without Active": nil, "with Active": func(context.Context, record.DB, int64) (bool, error) { return true, nil },
		} {
			later := open(t, s.db, func(o *oauth.Settings) {
				o.Active, o.Lock, o.Registration = active, nil, false
				if active != nil {
					o.Lock = func(context.Context, record.Tx, int64) error { return nil }
				}
				o.Resources = []oauth.Resource{{Path: "/api", Machines: true, Scopes: []oauth.Scope{{Name: "orders.read"}}}}
			})
			for _, form := range []url.Values{refresh(client, text(t, tokens, "refresh_token")), trade(client, code)} {
				if answer := later.form("/oauth/token", 400, form); answer["error"] != "invalid_grant" {
					t.Error(name, answer)
				}
			}
			later.call("GET", text(t, tokens, "access_token"), 401)
			if list, err := later.server.Connections(t.Context(), ada); err != nil || len(list) != 1 || len(list[0].Scopes) != 0 {
				t.Error(name, list, err)
			}
			if _, err := later.server.Disconnect(t.Context(), grace, client); !errors.Is(err, sql.ErrNoRows) {
				t.Error(name, err)
			}
		}
		// Nothing was used up, so it works again if that was a mistake.
		s.form("/oauth/token", 200, trade(client, code))
	})
}

// A page about a user's apps knows as much about each as AddClient said.
func TestConnectedClient(t *testing.T) {
	bothWith(t, machines, func(t *testing.T, s *site) {
		client, secret := s.add(oauth.NewClient{Name: "Search", Redirects: []string{callback}, Introspects: []string{"/api"}})
		s.form("/oauth/token", 200, trade(client, s.approve(client, ada), "client_secret", secret))
		list, err := s.server.Connections(t.Context(), ada)
		if err != nil || len(list) != 1 || !list[0].Client.Confidential || list[0].Client.Machine || !slices.Equal(list[0].Client.Introspects, []string{"/api"}) {
			t.Fatal(list, err)
		}
	})
}

func TestNewClients(t *testing.T) {
	t.Parallel()
	s := open(t, sqlite.Wrap(testdb.SQLite(t, users, oauth.SQLiteMigrations())), machines)
	plain := open(t, sqlite.Wrap(testdb.SQLite(t, users, oauth.SQLiteMigrations())), nil)
	back := []string{callback}
	for name, c := range map[string]oauth.NewClient{
		"a program without scopes":   {Name: "x", Machine: true},
		"a program with a redirect":  {Name: "x", Machine: true, Scopes: []string{"orders.export"}, Redirects: back},
		"a trusted program":          {Name: "x", Machine: true, Scopes: []string{"orders.export"}, Trusted: true},
		"a program with user scopes": {Name: "x", Machine: true, Scopes: []string{"orders.read"}},
		"an app with program scopes": {Name: "x", Redirects: back, Scopes: []string{"orders.export"}},
		"an unknown resource":        {Name: "x", Introspects: []string{"/other"}},
		"an app without a redirect":  {Name: "x", Confidential: true},
	} {
		if _, err := s.server.AddClient(t.Context(), c); err == nil {
			t.Error("allowed", name)
		}
	}
	if _, err := plain.server.AddClient(t.Context(), oauth.NewClient{Name: "x", Introspects: []string{"/api"}}); err == nil || !strings.Contains(err.Error(), "Introspection") {
		t.Error(err)
	}
	about := s.send("GET", "/.well-known/oauth-authorization-server", "", "", 200)
	if about["introspection_endpoint"] != origin+"/oauth/introspect" || !slices.Contains(about["grant_types_supported"].([]any), any("client_credentials")) ||
		slices.Contains(about["introspection_endpoint_auth_methods_supported"].([]any), any("none")) {
		t.Error(about)
	}
	if about = plain.send("GET", "/.well-known/oauth-authorization-server", "", "", 200); about["introspection_endpoint"] != nil || len(about["grant_types_supported"].([]any)) != 2 {
		t.Error(about)
	}
}

// A server for programs alone doesn't offer what only users need.
func TestProgramsAlone(t *testing.T) {
	t.Parallel()
	alone := func(o *oauth.Settings) {
		machines(o)
		o.Resources, o.Active, o.Lock, o.Registration = o.Resources[1:], nil, nil, false
	}
	s := open(t, sqlite.Wrap(testdb.SQLite(t, users, oauth.SQLiteMigrations())), alone)
	about := s.send("GET", "/.well-known/oauth-authorization-server", "", "", 200)
	if _, has := about["authorization_endpoint"]; has || len(about["response_types_supported"].([]any)) != 0 ||
		!slices.Equal(about["grant_types_supported"].([]any), []any{"client_credentials"}) || slices.Contains(about["token_endpoint_auth_methods_supported"].([]any), any("none")) {
		t.Error(about)
	}
	oauthtest.MachineToken(t, s.server, "/machine", "orders.export")
	settings := oauth.Settings{DB: s.db, Issuer: origin, Limits: memory.NewCounters(1), Registration: true, Resources: []oauth.Resource{{Path: "/machine", Machines: true, Scopes: []oauth.Scope{{Name: "x"}}}}}
	if _, err := oauth.New(settings); err == nil || !strings.Contains(err.Error(), "Registration") {
		t.Error(err)
	}
}

func TestSweepSecretsAndMachineTokens(t *testing.T) {
	bothWith(t, func(o *oauth.Settings) { machines(o); o.Now = nil }, func(t *testing.T, s *site) {
		client, secret := s.add(oauth.NewClient{Name: "Export", Machine: true, Scopes: []string{"orders.export"}})
		s.replace(client, time.Hour)
		for range 2 {
			s.basic("/oauth/token", client, secret, 200, ownTokens())
		}
		sweep := oauth.Sweep(s.db)
		if n, _, err := sweep(t.Context()); n != 0 || err != nil {
			t.Fatal("deleted what still works", n, err)
		}
		tables := []string{"grail_oauth.tokens SET access_expires_at", "grail_oauth.client_secrets SET expires_at"}
		for _, table := range tables {
			if s.db.Dialect() == arel.SQLite {
				table = strings.Replace(table, "grail_oauth.", "grail_oauth_", 1)
			}
			if _, err := s.db.Exec(t.Context(), "UPDATE "+table+"=1 WHERE "+table[strings.LastIndex(table, " ")+1:]+" IS NOT NULL"); err != nil {
				t.Fatal(err)
			}
		}
		if n, _, err := sweep(t.Context()); n != 3 || err != nil {
			t.Fatal(n, err)
		}
	})
}

// An admin ends somebody else's access in a transaction of their own.
func TestDisconnectIn(t *testing.T) {
	both(t, func(t *testing.T, s *site) {
		client := s.registered()
		access := text(t, s.connect(client, ada), "access_token")
		s.kinds()
		undo := errors.New("not an admin after all")
		end := func(result error) error {
			return s.db.Transaction(t.Context(), func(tx record.Tx) error {
				ended, err := s.server.DisconnectIn(t.Context(), tx, ada, client, grace)
				if err == nil && ended.ID != client {
					t.Error(ended)
				}
				return errors.Join(err, result)
			})
		}
		if err := end(undo); !errors.Is(err, undo) {
			t.Fatal(err)
		}
		s.call("GET", access, 200)
		if len(s.kinds()) != 0 {
			t.Fatal("reported what was undone")
		}
		if err := end(nil); err != nil {
			t.Fatal(err)
		}
		s.call("GET", access, 401)
		if len(s.events) != 1 || s.events[0].UserID != ada || s.events[0].ActorID != grace || s.events[0].Kind != oauth.Revoked {
			t.Fatal(s.events)
		}
		if err := end(nil); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
		s.connect(client, ada)
		s.kinds()
		if ended, err := s.server.Disconnect(context.WithoutCancel(t.Context()), ada, client); err != nil || ended.ID != client || ended.Name == "" || s.events[0].ActorID != ada {
			t.Fatal(err, s.events)
		}
	})
}

// The client can end the last connection while somebody disconnects it. Whoever comes
// second ended nothing, so they aren't told that they did, and no event names them.
func TestDisconnectAfterRevoke(t *testing.T) {
	t.Parallel()
	pool := internaldb.Postgres(t, users, oauth.Migrations())
	s := open(t, pgdb.Wrap(pool), nil)
	client := s.registered()
	s.connect(client, ada)
	s.kinds()
	ctx := t.Context()
	first, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck // Only for a failed test.
	if _, err := first.Exec(ctx, `UPDATE grail_oauth.connections SET ended_at=1,end_reason='revoked' WHERE user_id=$1`, ada); err != nil {
		t.Fatal(err)
	}
	second := make(chan error, 1)
	go func() { _, err := s.server.Disconnect(ctx, ada, client); second <- err }()
	for waiting := false; !waiting; {
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
	}
	if err := first.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-second; !errors.Is(err, sql.ErrNoRows) || len(s.kinds()) != 0 {
		t.Error(err, s.events)
	}
}
