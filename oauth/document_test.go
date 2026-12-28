package oauth_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/cache/memory"
	"github.com/mbriggs/grail/internal/oauthhook"
	"github.com/mbriggs/grail/oauth"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/web"
)

const (
	laptopID  = "https://apps.example/oauth/laptop.json"
	laptopDoc = `{"client_id":"` + laptopID + `","client_name":"Laptop","client_uri":"https://apps.example","redirect_uris":["http://localhost/callback","http://127.0.0.1/callback"],
 "grant_types":["authorization_code","refresh_token"],"response_types":["code"],"token_endpoint_auth_method":"none"}`
	// ChatGPT's has both ways of signing in, and a grant that isn't offered here.
	hostedID  = "https://chat.example/oauth/client.json"
	hostedDoc = `{"client_id":"` + hostedID + `","client_name":"Chat","redirect_uris":["https://chat.example/back"],"jwks_uri":"https://chat.example/jwks.json",
 "token_endpoint_auth_method":"private_key_jwt","token_endpoint_auth_methods_supported":["none","private_key_jwt"],
 "grant_types":["authorization_code","refresh_token","urn:ietf:params:oauth:grant-type:jwt-bearer"],"response_types":["code"]}`
)

// sites are what the internet has.
type sites struct {
	mu      sync.Mutex
	body    map[string]string
	header  http.Header
	status  int
	fetched []*http.Request
	// hold keeps each fetch waiting until it is closed.
	hold chan struct{}
}

func (w *sites) RoundTrip(r *http.Request) (*http.Response, error) {
	w.mu.Lock()
	w.fetched = append(w.fetched, r)
	hold := w.hold
	w.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	body, found := w.body[r.URL.String()]
	if !found {
		return nil, errors.New("no such site")
	}
	answer := httptest.NewRecorder()
	answer.Header().Set("Content-Type", "application/json")
	for name, values := range w.header {
		answer.Header()[name] = values
	}
	answer.WriteHeader(max(w.status, http.StatusOK))
	if _, err := io.WriteString(answer, body); err != nil {
		return nil, err
	}
	return answer.Result(), nil
}

func (w *sites) count() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.fetched)
}

func (w *sites) set(change func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	change()
}

// online is a site that takes client documents, and the internet around it.
func online(t *testing.T, from *site) (*site, *sites) {
	t.Helper()
	s := open(t, from.db, func(settings *oauth.Settings) { settings.ClientDocuments = true })
	web := &sites{body: map[string]string{laptopID: laptopDoc, hostedID: hostedDoc}}
	oauthhook.Documents(s.server, web)
	return s, web
}

// refusedAs also checks that nobody is sent to an app that isn't known here.
func refusedAs(t *testing.T, err error, code string) {
	t.Helper()
	refusal, ok := errors.AsType[*oauth.Refusal](err)
	if !ok || refusal.Code != code || refusal.Redirect != "" {
		t.Fatalf("got %+v, want a refusal with %s and no redirect", err, code)
	}
}

func TestClientDocument(t *testing.T) {
	both(t, func(t *testing.T, s *site) {
		s, web := online(t, s)
		request, err := s.server.Authorization(t.Context(), ask(laptopID))
		if err != nil {
			t.Fatal(err)
		}
		if c := request.Client; c.Site() != "apps.example" || c.Name != "apps.example: Laptop" || c.Trusted || c.Confidential || c.Source() != oauth.FromDocument {
			t.Errorf("got %+v", c)
		}
		if n := s.count("clients"); n != 0 {
			t.Errorf("looking at the page saved %d clients", n)
		}
		sent := web.fetched[0]
		if sent.Method != "GET" || sent.Header.Get("Accept") != "application/json" || sent.Header.Get("Accept-Encoding") != "identity" || sent.Header.Get("Cookie") != "" {
			t.Errorf("sent %v", sent.Header)
		}

		s.kinds()
		tokens := s.connect(laptopID, ada)
		if n := web.count(); n != 1 {
			t.Errorf("fetched %d times", n)
		}
		for _, e := range s.events {
			if e.ClientSource != oauth.FromDocument || e.ClientID != laptopID {
				t.Errorf("got %+v", e)
			}
		}
		// Its own site being down ends nothing.
		s.wait(48 * time.Hour)
		web.set(func() { clear(web.body) })
		next := s.form("/oauth/token", 200, refresh(laptopID, text(t, tokens, "refresh_token")))
		s.call("GET", text(t, next, "access_token"), 200)
		_, err = s.tryApprove(laptopID, ada)
		refusedAs(t, err, "invalid_client")

		list, err := s.server.Connections(t.Context(), ada)
		if err != nil || len(list) != 1 || list[0].Client.Site() != "apps.example" {
			t.Fatalf("got %+v, %v", list, err)
		}
		gone, err := s.server.Disconnect(t.Context(), ada, laptopID)
		if err != nil || gone.Site() != "apps.example" {
			t.Fatalf("got %+v, %v", gone, err)
		}
		wants(t, s.form("/oauth/token", 400, refresh(laptopID, text(t, next, "refresh_token"))), "invalid_grant")
	})
}

// A hosted client that could sign in with a key can also do without.
func TestHostedDocument(t *testing.T) {
	both(t, func(t *testing.T, s *site) {
		s, _ = online(t, s)
		back := "https://chat.example/back"
		code := s.approve(hostedID, ada, "redirect_uri", back)
		s.form("/oauth/token", 200, trade(hostedID, code, "redirect_uri", back))
	})
}

func TestDocumentSendsNoProof(t *testing.T) {
	both(t, func(t *testing.T, s *site) {
		s, _ = online(t, s)
		code := s.approve(laptopID, ada)
		for _, field := range []string{"client_secret", "client_assertion", "client_assertion_type"} {
			wants(t, s.form("/oauth/token", 400, trade(laptopID, code, field, "")), "invalid_client")
		}
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/oauth/token", strings.NewReader(trade(laptopID, code).Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.SetBasicAuth(url.QueryEscape(laptopID), "")
		s.client.Do(r, 401)
		s.form("/oauth/token", 200, trade(laptopID, code))
	})
}

func TestDocumentChanges(t *testing.T) {
	both(t, func(t *testing.T, s *site) {
		s, web := online(t, s)
		tokens := s.connect(laptopID, ada)
		web.set(func() {
			web.body[laptopID] = strings.NewReplacer("Laptop", "Notebook", "http://127.0.0.1/callback", "https://apps.example/back").Replace(laptopDoc)
		})
		s.approve(laptopID, ada) // Still fresh.
		s.wait(6 * time.Minute)
		_, err := s.tryApprove(laptopID, ada)
		refusedAs(t, err, "invalid_request")
		s.approve(laptopID, ada, "redirect_uri", "https://apps.example/back")
		list, err := s.server.Connections(t.Context(), ada)
		if err != nil || len(list) != 1 || list[0].Client.Name != "apps.example: Notebook" || s.count("clients") != 1 {
			t.Errorf("got %+v, %v", list, err)
		}
		// A site's mistake refuses new approvals, and ends nothing.
		s.wait(6 * time.Minute)
		web.set(func() { web.body[laptopID] = strings.Replace(laptopDoc, laptopID, hostedID, 1) })
		_, err = s.tryApprove(laptopID, ada)
		refusedAs(t, err, "invalid_client")
		s.form("/oauth/token", 200, refresh(laptopID, text(t, tokens, "refresh_token")))
	})
}

func TestSweepDocuments(t *testing.T) {
	both(t, func(t *testing.T, s *site) {
		s, _ = online(t, s)
		s.approve(laptopID, ada)
		const back = "https://chat.example/back"
		s.form("/oauth/token", 200, trade(hostedID, s.approve(hostedID, ada, "redirect_uri", back), "redirect_uri", back))
		s.wait(25 * time.Hour)
		if _, _, err := oauth.SweepAt(t.Context(), s.db, s.now().Unix()); err != nil {
			t.Fatal(err)
		}
		if n := s.count("clients"); n != 1 {
			t.Errorf("%d clients are left, want the connected one", n)
		}
	})
}

func alone(t *testing.T) (*site, *sites) {
	t.Helper()
	return online(t, sqliteSite(t))
}

func TestRefusedDocuments(t *testing.T) {
	t.Parallel()
	change := func(from, to string) string {
		if !strings.Contains(laptopDoc, from) {
			t.Fatal("no " + from)
		}
		return strings.Replace(laptopDoc, from, to, 1)
	}
	const none = `"token_endpoint_auth_method":"none"`
	for name, body := range map[string]string{
		"another client":      change(laptopID, laptopID+"/"),
		"not JSON":            "<html>",
		"a list":              "[]",
		"a repeated field":    change(`"client_name":"Laptop"`, `"client_name":"Laptop","client_name":"Bank"`),
		"redirects as text":   change(`["http://localhost/callback","http://127.0.0.1/callback"]`, `"http://127.0.0.1/callback"`),
		"no usable redirect":  change(`["http://localhost/callback","http://127.0.0.1/callback"]`, `["javascript:alert(1)","http://apps.example/"]`),
		"too many redirects":  change(`"http://localhost/callback"`, `"http://localhost/callback"`+strings.Repeat(`,"http://localhost/x"`, 10)),
		"a long name":         change("Laptop", strings.Repeat("x", 101)),
		"a secret":            change(none, none+`,"client_secret":"x"`),
		"a shared secret":     change(none, `"token_endpoint_auth_methods_supported":["none","client_secret_post"]`),
		"only a key":          change(none, `"token_endpoint_auth_method":"private_key_jwt"`),
		"methods that differ": change(none, `"token_endpoint_auth_method":"tls_client_auth","token_endpoint_auth_methods_supported":["none"]`),
		"no methods":          change(none, `"token_endpoint_auth_methods_supported":[]`),
		"two sets of keys":    change(none, none+`,"jwks":{"keys":[]},"jwks_uri":"https://apps.example/keys"`),
		"another grant":       change(`"grant_types":["authorization_code",`, `"grant_types":[`),
		"another response":    change(`["code"]`, `["token"]`),
		"too large":           change("Laptop", "Laptop"+strings.Repeat(" ", 6<<10)),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, web := alone(t)
			web.body[laptopID] = body
			_, err := s.server.Authorization(t.Context(), ask(laptopID))
			refusedAs(t, err, "invalid_client")
			// A refusal isn't remembered.
			web.set(func() { web.body[laptopID] = laptopDoc })
			s.approve(laptopID, ada)
		})
	}
}

func TestAcceptedDocuments(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"the least":           `{"client_id":"` + laptopID + `","redirect_uris":["http://127.0.0.1/callback"]}`,
		"no keys":             strings.Replace(laptopDoc, "{", `{"jwks":null,"jwks_uri":"https://apps.example/keys",`, 1),
		"one refused address": strings.Replace(laptopDoc, `"http://localhost/callback"`, `"laptop:/callback"`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, web := alone(t)
			web.body[laptopID] = body
			s.approve(laptopID, ada)
		})
	}
	t.Run("fewer scopes", func(t *testing.T) {
		t.Parallel()
		s, web := alone(t)
		web.body[laptopID] = strings.Replace(laptopDoc, "{", `{"scope":"orders.read other",`, 1)
		request, err := s.server.Authorization(t.Context(), ask(laptopID))
		if err != nil || !slices.Equal(request.ScopeNames(), []string{"orders.read"}) {
			t.Errorf("got %v, %v", request.ScopeNames(), err)
		}
	})
}

func TestDocumentAnswers(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*sites){
		"a redirect": func(w *sites) { w.status, w.header = 302, http.Header{"Location": {hostedID}} },
		"an error":   func(w *sites) { w.status = 404 },
		"created":    func(w *sites) { w.status = 201 },
		"a web page": func(w *sites) { w.header = http.Header{"Content-Type": {"text/html"}} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, web := alone(t)
			change(web)
			_, err := s.server.Authorization(t.Context(), ask(laptopID))
			refusedAs(t, err, "invalid_client")
			if n := web.count(); n != 1 {
				t.Errorf("fetched %d times", n)
			}
		})
	}
}

func TestDocumentAddresses(t *testing.T) {
	t.Parallel()
	s, web := alone(t)
	for _, id := range []string{
		"https://", "https://apps.example", "https://apps.example/", "https://apps.example:443/a", "https://apps.example:8443/a", "https://APPS.example/a",
		"https://me@apps.example/a", "https://apps.example/a?b=c", "https://apps.example/a?", "https://apps.example/a#b", "https://apps.example/a/../b",
		"https://apps.example/%2e%2E/b", "https://apps.example/./b", `https://apps.example\@bank.example/a`, "https://127.0.0.1/a", "https://93.184.216.34/a", "https://[::1]/a",
		"https://apps.example/a b", "https://apps.example/\x00", "https://bücher.example/a", "https://apps.example/" + strings.Repeat("a", 255), origin + "/api",
	} {
		_, err := s.server.Authorization(t.Context(), ask(id))
		refusedAs(t, err, "invalid_client")
	}
	if n := web.count(); n != 0 {
		t.Errorf("fetched %d times", n)
	}
}

func TestDocumentFreshness(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		control string
		life    time.Duration
		age     string
	}{
		{"", 5 * time.Minute, ""}, {"public, max-age=60", time.Minute, ""}, {"max-age=9999999", 24 * time.Hour, ""}, {"max-age=99999999999", 24 * time.Hour, ""},
		{"max-age=0", 0, ""}, {"no-store", 0, ""}, {"max-age=60, no-cache", 0, ""}, {"max-age=soon", 0, ""}, {"max-age=600, max-age=60", time.Minute, ""},
		{"max-age=600", 9 * time.Minute, "60"}, {"max-age=60", 0, "90"}, {"max-age=120", 0, "old"},
	} {
		t.Run(test.control+" "+test.age, func(t *testing.T) {
			t.Parallel()
			s, web := alone(t)
			web.header = http.Header{"Cache-Control": {test.control}}
			if test.age != "" {
				web.header["Age"] = []string{test.age}
			}
			look := func() {
				if _, err := s.server.Authorization(t.Context(), ask(laptopID)); err != nil {
					t.Fatal(err)
				}
			}
			look()
			if test.life > 0 {
				s.wait(test.life - time.Second)
				look()
				if n := web.count(); n != 1 {
					t.Errorf("fetched %d times while it was fresh", n)
				}
				s.wait(time.Second)
			}
			look()
			if n := web.count(); n != 2 {
				t.Errorf("fetched %d times, want 2", n)
			}
		})
	}
}

// Requests at the same time share one fetch, whatever comes of it. Its document isn't kept
// here, so a second fetch would show.
func TestDocumentsAtOnce(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{"found": laptopDoc, "refused": "{}"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				server, web := bare(t, memory.NewCounters(1<<10))
				web.header, web.hold = http.Header{"Cache-Control": {"no-store"}}, make(chan struct{})
				web.body[laptopID] = body
				first, leave := context.WithCancel(t.Context())
				answers := make(chan error, 10)
				look := func(ctx context.Context) {
					_, err := server.Authorization(ctx, ask(laptopID))
					answers <- err
				}
				go look(first)
				synctest.Wait()
				for range cap(answers) - 1 {
					go look(t.Context())
				}
				synctest.Wait()
				leave() // The others still get their answer.
				synctest.Wait()
				close(web.hold)
				for range cap(answers) {
					if err := <-answers; (err == nil) != (name == "found") {
						t.Error(err)
					}
				}
				if n := web.count(); n != 1 {
					t.Errorf("fetched %d times", n)
				}
			})
		})
	}
}

// stuck is a counter whose backend doesn't answer.
type stuck struct {
	web.Counter
	free bool
}

func (c *stuck) Increment(ctx context.Context, key string, ttl time.Duration) (int64, error) {
	if c.free {
		return c.Counter.Increment(ctx, key, ttl)
	}
	<-ctx.Done()
	return 0, ctx.Err()
}

func TestDocumentCounterStuck(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		counter := &stuck{Counter: memory.NewCounters(1 << 10)}
		server, _ := bare(t, counter)
		if _, err := server.Authorization(t.Context(), ask(laptopID)); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		counter.free = true
		if _, err := server.Authorization(t.Context(), ask(laptopID)); err != nil {
			t.Error("the next request failed too:", err)
		}
	})
}

// The page's form sends back what it showed, so a document that asks for more by then
// doesn't get it.
func TestDocumentAsksForMore(t *testing.T) {
	t.Parallel()
	s, web := alone(t)
	web.header = http.Header{"Cache-Control": {"no-store"}}
	web.body[laptopID] = strings.Replace(laptopDoc, "{", `{"scope":"orders.read",`, 1)
	page, err := s.server.Authorization(t.Context(), ask(laptopID))
	if err != nil {
		t.Fatal(err)
	}
	web.set(func() { web.body[laptopID] = laptopDoc })
	now, err := s.server.Authorization(t.Context(), ask(laptopID))
	if err != nil || len(now.Scopes) != 2 {
		t.Fatal(now.Scopes, err)
	}
	if _, err = record.Transaction(t.Context(), s.db, func(tx record.Tx) (oauth.Answer, error) {
		return s.server.Approve(t.Context(), tx, now, oauth.Approval{UserID: ada, Scopes: page.ScopeNames()})
	}); err != nil {
		t.Fatal(err)
	}
	list, err := s.server.Connections(t.Context(), ada)
	if err != nil || len(list) != 1 || len(list[0].Scopes) != 1 || list[0].Scopes[0].Name != "orders.read" {
		t.Errorf("got %+v, %v", list, err)
	}
}

func TestOwnHost(t *testing.T) {
	t.Parallel()
	for _, issuer := range []string{origin, "https://Shop.example", "https://shop.example:443"} {
		s := open(t, sqliteSite(t).db, func(settings *oauth.Settings) { settings.Issuer = issuer })
		internet := &sites{}
		oauthhook.Documents(s.server, internet)
		_, err := s.server.Authorization(t.Context(), ask("https://shop.example/files/client.json"))
		refusedAs(t, err, "invalid_client")
		if n := internet.count(); n != 0 {
			t.Errorf("%s fetched its own page", issuer)
		}
	}
}

// A mistake in the rest of a request must not send anyone to an app that nobody added.
func TestDocumentMistakes(t *testing.T) {
	t.Parallel()
	s, _ := alone(t)
	for code, change := range map[string][]string{
		"unsupported_response_type": {"response_type", "token"}, "invalid_scope": {"scope", "unknown"},
		"invalid_target": {"resource", origin + "/other"}, "invalid_request": {"code_challenge_method", "plain"},
	} {
		_, err := s.server.Authorization(t.Context(), ask(laptopID, change...))
		refusedAs(t, err, code)
	}
}

func TestDocumentRevokes(t *testing.T) {
	both(t, func(t *testing.T, s *site) {
		s, _ = online(t, s)
		tokens := s.connect(laptopID, ada)
		s.form("/oauth/revoke", 200, url.Values{"client_id": {laptopID}, "token": {text(t, tokens, "refresh_token")}})
		s.call("GET", text(t, tokens, "access_token"), 401)
	})
}

func TestRacingDocumentApprovals(t *testing.T) {
	both(t, func(t *testing.T, s *site) {
		s, _ = online(t, s)
		failures := make(chan error, 6)
		for i := range cap(failures) {
			go func() {
				_, err := s.tryApprove(laptopID, []int64{ada, grace}[i%2])
				failures <- err
			}()
		}
		for range cap(failures) {
			if err := <-failures; err != nil {
				t.Error(err)
			}
		}
		if n := s.count("clients"); n != 1 {
			t.Errorf("%d clients", n)
		}
	})
}

// bare is a server that never gets as far as its database.
func bare(t *testing.T, limits web.Counter) (*oauth.Server, *sites) {
	t.Helper()
	server, err := oauth.New(oauth.Settings{DB: noDB{}, Issuer: origin, Limits: limits,
		Resources: []oauth.Resource{{Path: "/api", Scopes: []oauth.Scope{{Name: "orders.read", Label: "See your orders"}}}},
		Active:    func(context.Context, record.DB, int64) (bool, error) { return true, nil },
		Lock:      func(context.Context, record.Tx, int64) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	internet := &sites{body: map[string]string{laptopID: laptopDoc}}
	oauthhook.Documents(server, internet)
	return server, internet
}

type noDB struct{ record.DB }

func TestDocumentLimit(t *testing.T) {
	t.Parallel()
	s, web := alone(t)
	for i := range 61 {
		_, err := s.server.Authorization(t.Context(), ask(fmt.Sprintf("https://apps.example/%d", i)))
		if code := "invalid_client"; i < 60 {
			refusedAs(t, err, code)
		} else {
			refusedAs(t, err, "temporarily_unavailable")
		}
	}
	if n := web.count(); n != 60 {
		t.Errorf("fetched %d times", n)
	}
	// Another site has its own.
	s.approve(hostedID, ada, "redirect_uri", "https://chat.example/back")
}

func TestWithoutDocuments(t *testing.T) {
	both(t, func(t *testing.T, s *site) {
		on, _ := online(t, s)
		tokens := on.connect(laptopID, ada)
		if on.send("GET", "/.well-known/oauth-authorization-server", "", "", 200)["client_id_metadata_document_supported"] != true {
			t.Error("the metadata doesn't offer it")
		}
		if _, found := s.send("GET", "/.well-known/oauth-authorization-server", "", "", 200)["client_id_metadata_document_supported"]; found {
			t.Error("the metadata offers it")
		}
		// Turning it off takes no new approvals. Those who are connected stay.
		_, err := s.tryApprove(laptopID, ada)
		refusedAs(t, err, "invalid_client")
		s.form("/oauth/token", 200, refresh(laptopID, text(t, tokens, "refresh_token")))
	})
}

// openDoors counts nothing, so that a test can fetch as much as it wants.
type openDoors struct{ web.Counter }

func (openDoors) Increment(context.Context, string, time.Duration) (int64, error) { return 1, nil }

// Strangers choose the IDs, so what a process remembers has a limit.
func TestManyDocuments(t *testing.T) {
	t.Parallel()
	const room = 1000
	id := func(i int) string { return fmt.Sprintf("https://apps.example/%d", i) }
	fill := func(t *testing.T) (look func(int) error, internet *sites) {
		t.Helper()
		server, internet := bare(t, openDoors{memory.NewCounters(1 << 10)})
		for i := range room + 2 {
			internet.body[id(i)] = strings.Replace(laptopDoc, laptopID, id(i), 1)
		}
		return func(i int) error {
			_, err := server.Authorization(t.Context(), ask(id(i)))
			return err
		}, internet
	}
	t.Run("known", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			look, internet := fill(t)
			for i := range room + 1 {
				if err := look(i); err != nil {
					t.Fatal(err)
				}
			}
			// One made room, and the newest stayed.
			if err := look(room); err != nil || internet.count() != room+1 {
				t.Errorf("fetched %d times, %v", internet.count(), err)
			}
			for i := range room {
				if err := look(i); err != nil {
					t.Fatal(err)
				}
			}
			if internet.count() == room+1 {
				t.Error("remembered more than it has room for")
			}
			time.Sleep(6 * time.Minute) // Now all of them are old.
			if err := look(room + 1); err != nil {
				t.Error(err)
			}
		})
	})
	t.Run("under way", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			look, internet := fill(t)
			internet.hold = make(chan struct{})
			answers := make(chan error, room)
			for i := range room {
				go func() { answers <- look(i) }()
			}
			synctest.Wait()
			refusedAs(t, look(room), "temporarily_unavailable")
			close(internet.hold)
			for range room {
				if err := <-answers; err != nil {
					t.Fatal(err)
				}
			}
			if err := look(room); err != nil {
				t.Error(err)
			}
		})
	})
}
