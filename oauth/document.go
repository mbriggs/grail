package oauth

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/oauthhook"
	"github.com/mbriggs/grail/publichttp"
	"github.com/mbriggs/grail/web"
)

const (
	maxDocument   = 5 << 10
	maxDocumentID = 255
	// maxDocuments bounds what strangers can make a process remember.
	maxDocuments = 1000
	documentTime = 5 * time.Second
	documentLife = 5 * time.Minute
	documentMost = 24 * time.Hour
)

var (
	// These are for everybody, so one person who opens the page often has to stay below them.
	siteLimit     = web.RateLimit{Scope: "oauth-document-site", Max: 60, Within: time.Minute}
	documentLimit = web.RateLimit{Scope: "oauth-document", Max: 300, Within: time.Minute}
)

// document is what a client says about itself at the URL that is its ID, as
// draft-ietf-oauth-client-id-metadata-document describes.
type document struct {
	ID        string         `json:"client_id"`
	Name      string         `json:"client_name"`
	Redirects []string       `json:"redirect_uris"`
	Grants    []string       `json:"grant_types"`
	Responses []string       `json:"response_types"`
	Scope     string         `json:"scope"`
	SignIn    *string        `json:"token_endpoint_auth_method"`
	SignIns   []string       `json:"token_endpoint_auth_methods_supported"`
	Secret    jsontext.Value `json:"client_secret"`
	SecretEnd jsontext.Value `json:"client_secret_expires_at"`
	Keys      jsontext.Value `json:"jwks"`
	KeysURL   jsontext.Value `json:"jwks_uri"`
}

// documentURL reports whether an ID can be the address of a client's document. IDs are
// compared as they are, so there is one way to write each.
func documentURL(id string) (*url.URL, bool) {
	if len(id) > maxDocumentID || !strings.HasPrefix(id, "https://") || strings.ContainsAny(id, `?#\`) ||
		strings.ContainsFunc(id, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return nil, false
	}
	u, err := url.Parse(id)
	if err != nil || u.User != nil || u.Host != strings.ToLower(u.Hostname()) || !plainHost.MatchString(u.Host) || len(u.Path) < 2 {
		return nil, false
	}
	if _, err := netip.ParseAddr(u.Host); err == nil {
		return nil, false
	}
	// Path has %2e decoded.
	return u, !slices.ContainsFunc(strings.Split(u.Path, "/"), func(part string) bool { return part == "." || part == ".." })
}

func given(field jsontext.Value) bool { return field != nil && field.Kind() != 'n' }

// client checks a document. The reason is for the application's log.
func (d document) client(id string) (Client, error) {
	switch {
	case d.ID != id:
		return Client{}, errors.New("it names another client_id")
	case d.Secret != nil || d.SecretEnd != nil:
		return Client{}, errors.New("it has a client secret, which anyone could read")
	case given(d.Keys) && given(d.KeysURL):
		return Client{}, errors.New("it has both jwks and jwks_uri")
	case d.Grants != nil && !slices.Contains(d.Grants, "authorization_code") || d.Responses != nil && !slices.Contains(d.Responses, "code"):
		return Client{}, errors.New("it doesn't use the authorization code flow")
	}
	if err := d.checkSignIn(); err != nil {
		return Client{}, err
	}
	c := Client{ID: id, Name: plainName(d.Name), Document: true, Scopes: strings.Fields(d.Scope)}
	if utf8.RuneCountInString(c.Name) > 100 {
		return Client{}, ErrName
	}
	// An approval page from before there was Site shows only the name, which can say anything.
	c.Name = c.Site() + ": " + c.Name
	var err error
	c.Redirects, err = d.usable()
	return c, err
}

// usable leaves out redirects that aren't allowed here, since a document is for every server.
func (d document) usable() (redirects []string, err error) {
	if len(d.Redirects) > maxRedirects {
		return nil, fmt.Errorf("it has more than %d redirect URIs", maxRedirects)
	}
	for _, redirect := range d.Redirects {
		if _, err := parseRedirect(redirect); err == nil {
			redirects = append(redirects, redirect)
		}
	}
	if len(redirects) == 0 {
		return nil, ErrRedirect
	}
	return redirects, nil
}

// checkSignIn wants a client that signs in with nothing. Its document is public, so a
// shared secret can't be one.
func (d document) checkSignIn() error {
	methods := d.SignIns
	if methods == nil {
		methods = []string{"none"}
		if d.SignIn != nil {
			methods = []string{*d.SignIn}
		}
	} else if d.SignIn != nil && !slices.Contains(methods, *d.SignIn) {
		return errors.New("its token_endpoint_auth_method isn't among those it supports")
	}
	if slices.ContainsFunc(methods, func(m string) bool { return strings.HasPrefix(m, "client_secret") }) {
		return errors.New("it signs in with a shared secret")
	}
	if !slices.Contains(methods, "none") {
		return errors.New(`it doesn't offer the token endpoint auth method "none"`)
	}
	return nil
}

// documents remembers clients for as long as their sites allow. Requests for the same
// client at the same time share a fetch. Failures aren't kept.
type documents struct {
	http  *http.Client
	mu    sync.Mutex
	known map[string]*fetched
}

type fetched struct {
	done   chan struct{}
	client Client
	err    error
	// until is zero while the fetch is under way.
	until time.Time
}

func newDocuments(transport http.RoundTripper) *documents {
	return &documents{known: map[string]*fetched{},
		http: publichttp.Options{Transport: transport, Timeout: documentTime, MaxBytes: maxDocument, MaxRedirects: -1}.Client()}
}

var _ = func() bool {
	oauthhook.Documents = func(server any, web http.RoundTripper) {
		if s, ok := server.(*Server); ok {
			s.settings.ClientDocuments, s.documents = true, newDocuments(web)
		}
	}
	return true
}()

var (
	errDocument = &Refusal{Code: "invalid_client", Reason: "This app's details can't be read at the moment. Start again from the app."}
	errBusy     = &Refusal{Code: "temporarily_unavailable", Reason: "Too many apps are connecting. Try again in a minute."}
)

// documentClient finds the client whose ID is a URL. It isn't saved until a user approves it.
func (s *Server) documentClient(ctx context.Context, id string) (Client, error) {
	u, ok := documentURL(id)
	// This application's own pages describe nobody, whatever they can be made to say.
	own, err := url.Parse(s.settings.Issuer)
	if err != nil || !ok || strings.EqualFold(u.Host, own.Hostname()) {
		return Client{}, errDocument
	}
	if err = ctx.Err(); err != nil {
		return Client{}, err
	}
	f, mine := s.documents.claim(id, s.settings.Now())
	if f == nil {
		return Client{}, errBusy
	}
	if !mine {
		select {
		case <-f.done:
			return f.client.clone(), f.err
		case <-ctx.Done():
			return Client{}, ctx.Err()
		}
	}
	var life time.Duration
	var client Client
	err = errDocument
	// Others wait for this, so they hear even if it panics.
	defer func() { s.documents.settle(id, f, client, err, s.settings.Now(), life) }()
	// They may still be there when this request is gone. The time limit covers the counters too.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), documentTime)
	defer cancel()
	client, life, err = s.readDocument(ctx, id, u.Host)
	return client.clone(), err
}

// clone keeps one request from changing what another sees.
func (c Client) clone() Client {
	c.Redirects, c.Scopes = slices.Clone(c.Redirects), slices.Clone(c.Scopes)
	return c
}

func (s *Server) readDocument(ctx context.Context, id, site string) (Client, time.Duration, error) {
	for _, count := range []struct {
		limit web.RateLimit
		key   string
	}{{siteLimit, site}, {documentLimit, "all"}} {
		allowed, err := count.limit.Allow(ctx, s.settings.Limits, count.key)
		if err != nil {
			return Client{}, 0, err
		}
		if !allowed {
			return Client{}, 0, errBusy
		}
	}
	client, life, err := s.documents.fetch(ctx, id)
	if err != nil {
		slog.WarnContext(ctx, "oauth: a client's document was refused", "client_id", id, "error", err)
		return Client{}, 0, errDocument
	}
	return client, life, nil
}

// claim returns what is known about a client. If that is nothing, the caller has to
// find out and call settle. It returns nil if there is no room to.
func (d *documents) claim(id string, now time.Time) (f *fetched, mine bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if f = d.known[id]; f != nil && (f.until.IsZero() || now.Before(f.until)) {
		return f, false
	}
	delete(d.known, id)
	if len(d.known) >= maxDocuments {
		maps.DeleteFunc(d.known, func(_ string, f *fetched) bool { return !f.until.IsZero() && !now.Before(f.until) })
	}
	if len(d.known) >= maxDocuments {
		for other, f := range d.known {
			if !f.until.IsZero() {
				delete(d.known, other)
				break
			}
		}
	}
	if len(d.known) >= maxDocuments {
		return nil, false
	}
	f = &fetched{done: make(chan struct{})}
	d.known[id] = f
	return f, true
}

func (d *documents) settle(id string, f *fetched, client Client, err error, now time.Time, life time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	f.client, f.err, f.until = client, err, now.Add(life)
	if err != nil || life <= 0 {
		delete(d.known, id)
	}
	close(f.done)
}

func (d *documents) fetch(ctx context.Context, id string) (client Client, life time.Duration, failure error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, id, nil)
	if err != nil {
		return Client{}, 0, err
	}
	// Small compressed bodies can be large ones.
	r.Header = http.Header{"Accept": {"application/json"}, "Accept-Encoding": {"identity"}}
	response, err := d.http.Do(r)
	if err != nil {
		return Client{}, 0, err
	}
	defer func() { errtree.Append(&failure, response.Body.Close()) }()
	if response.StatusCode != http.StatusOK {
		return Client{}, 0, fmt.Errorf("the site answered with status %d", response.StatusCode)
	}
	media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || media != "application/json" && !(strings.HasPrefix(media, "application/") && strings.HasSuffix(media, "+json")) {
		return Client{}, 0, errors.New("the site didn't answer with JSON")
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return Client{}, 0, err
	}
	var told document
	if json.Unmarshal(body, &told) != nil {
		return Client{}, 0, errors.New("it isn't a JSON object with the fields of RFC 7591")
	}
	client, err = told.client(id)
	return client, freshness(response.Header), err
}

// freshness is how long a site lets others keep its answer, within reason. The time that
// it spent in a cache on the way counts.
func freshness(h http.Header) time.Duration {
	life, told := documentLife, false
	for part := range strings.SplitSeq(strings.ToLower(strings.Join(h.Values("Cache-Control"), ",")), ",") {
		name, value, _ := strings.Cut(strings.TrimSpace(part), "=")
		switch name {
		case "no-store", "no-cache":
			return 0
		case "max-age":
			allowed, ok := deltaSeconds(strings.Trim(value, `"`))
			if !ok {
				return 0
			}
			if !told || allowed < life {
				life, told = allowed, true
			}
		}
	}
	if spent := h.Get("Age"); told && spent != "" {
		age, ok := deltaSeconds(spent)
		if !ok {
			return 0
		}
		life = max(0, life-age)
	}
	return min(life, documentMost)
}

// deltaSeconds reads a number of seconds. One too large to hold is a very long time.
func deltaSeconds(text string) (time.Duration, bool) {
	n, err := strconv.ParseUint(text, 10, 31)
	return time.Duration(n) * time.Second, err == nil || errors.Is(err, strconv.ErrRange)
}
