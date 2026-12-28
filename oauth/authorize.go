package oauth

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/mbriggs/grail/record"
)

// Refusal is why a client's request to be approved can't go ahead. Its text is for
// the person who followed the client here.
type Refusal struct {
	// Code is the OAuth error.
	Code, Reason string
	// Redirect is where the browser should go instead of showing a page. It is empty
	// if the client isn't known well enough to send anyone to it.
	Redirect Answer
}

func (r *Refusal) Error() string { return r.Reason }

// Request is a client asking to be approved, once Authorization has checked it.
type Request struct {
	Client   Client
	Resource Resource
	// Scopes are what the client asked for.
	Scopes []Scope

	redirect         *url.URL
	state, challenge string
}

// challenges are a SHA-256 digest in base64.
var challenges = regexp.MustCompile(`\A[A-Za-z0-9_-]{43}\z`)

// Authorization checks the query that a client sent its user with. It fails with a
// Refusal. Check the query again when the user answers.
func (s *Server) Authorization(ctx context.Context, query url.Values) (Request, error) {
	for _, values := range query {
		if len(values) > 1 {
			return Request{}, &Refusal{Code: "invalid_request", Reason: "The app sent the same field twice."}
		}
	}
	client, err := s.asking(ctx, query.Get("client_id"))
	if errors.Is(err, sql.ErrNoRows) {
		return Request{}, &Refusal{Code: "invalid_client", Reason: "This app isn't registered here. Start again from the app."}
	}
	if err != nil {
		return Request{}, err
	}
	redirect, err := parseRedirect(query.Get("redirect_uri"))
	if err != nil || !client.allows(redirect) {
		return Request{}, &Refusal{Code: "invalid_request", Reason: "The app asked to send you somewhere it didn't register."}
	}
	r := Request{Client: client, redirect: redirect, state: query.Get("state"), challenge: query.Get("code_challenge")}
	if refusal := s.examine(&r, query); refusal != nil {
		// A client that nobody here added could use this to send visitors anywhere.
		if client.Source() == Added {
			refusal.Redirect = s.answer(redirect, r.state, url.Values{"error": {refusal.Code}, "error_description": {refusal.Reason}})
		}
		return Request{}, refusal
	}
	return r, nil
}

// asking finds the client that wants to be approved.
func (s *Server) asking(ctx context.Context, id string) (Client, error) {
	if !strings.HasPrefix(id, "https://") {
		return findClient(ctx, s.settings.DB, id)
	}
	if !s.settings.ClientDocuments {
		return Client{}, sql.ErrNoRows
	}
	return s.documentClient(ctx, id)
}

func (s *Server) examine(r *Request, query url.Values) *Refusal {
	switch {
	case query.Get("response_type") == "":
		return &Refusal{Code: "invalid_request", Reason: "The app didn't say what it wants."}
	case query.Get("response_type") != "code":
		return &Refusal{Code: "unsupported_response_type", Reason: "The app asked for something other than a code."}
	case !slices.Contains([]string{"", "query"}, query.Get("response_mode")):
		return &Refusal{Code: "invalid_request", Reason: "The app asked for its answer in a way that isn't offered."}
	case query.Get("code_challenge_method") != "S256" || !challenges.MatchString(r.challenge):
		return &Refusal{Code: "invalid_request", Reason: "The app has to use PKCE with S256."}
	}
	found := false
	if r.Resource, found = s.userResource(query.Get("resource")); !found {
		return &Refusal{Code: "invalid_target", Reason: "The app asked for something that isn't here."}
	}
	if r.Scopes = r.Resource.scopes(r.Resource.asked(query.Get("scope"), r.Client)); len(r.Scopes) == 0 {
		return &Refusal{Code: "invalid_scope", Reason: "The app asked for nothing that it can have."}
	}
	return nil
}

// Host is where the code goes, for people to read. Show it on the approval page,
// since a client can give itself any name.
func (r Request) Host() string { return hostOf(r.redirect) }

// Local reports whether the code goes to a program on the user's own computer.
func (r Request) Local() bool { return loopback(r.redirect) }

// ScopeNames are the scopes that the client asked for.
func (r Request) ScopeNames() []string { return Resource{Scopes: r.Scopes}.names() }

// Approval is a user's answer.
type Approval struct {
	UserID int64
	// Scopes are what the user allowed. Any that the client didn't ask for are left out.
	Scopes []string
}

var (
	// ErrInactive means that clients can't act for the user.
	ErrInactive = errors.New("oauth: the user can't approve clients")
	// ErrNoScopes means that an approval allows nothing.
	ErrNoScopes = errors.New("choose at least one thing to allow")
)

// Approve connects a client to a user, and returns where to send the browser. Check
// that the user is there in the same transaction, after holding their row.
func (s *Server) Approve(ctx context.Context, tx record.Tx, r Request, a Approval) (Answer, error) {
	if r.redirect == nil || a.UserID < 1 {
		return "", errors.New("oauth: Approve needs a request from Authorization and a user")
	}
	scopes := Resource{Scopes: r.Scopes}.offered(a.Scopes)
	if len(scopes) == 0 {
		return "", ErrNoScopes
	}
	if err := s.settings.Lock(ctx, tx, a.UserID); err != nil {
		return "", err
	}
	if active, err := s.settings.Active(ctx, tx, a.UserID); err != nil {
		return "", err
	} else if !active {
		return "", ErrInactive
	}
	code, now, resource := secret(), s.now(), s.resourceURL(r.Resource)
	if err := s.markApproved(ctx, tx, &r.Client); err != nil {
		return "", err
	}
	var id int64
	if err := row(ctx, tx, `INSERT INTO oauth.connections(client_id,user_id,resource,scopes,created_at) VALUES ($1,$2,$3,$4,$5) RETURNING id`,
		[]any{r.Client.key, a.UserID, resource, strings.Join(scopes, " "), now}, &id); err != nil {
		return "", err
	}
	if _, err := exec(ctx, tx, `INSERT INTO oauth.codes(connection_id,digest,redirect_uri,challenge,expires_at) VALUES ($1,$2,$3,$4,$5)`,
		id, digest(code), r.redirect.String(), r.challenge, now+seconds(codeLife)); err != nil {
		return "", err
	}
	err := s.announce(ctx, tx, Event{Kind: Approved, ClientID: r.Client.ID, ClientName: r.Client.Name, ClientSource: r.Client.Source(), UserID: a.UserID, ConnectionID: id, Resource: resource, Scopes: scopes})
	return s.answer(r.redirect, r.state, url.Values{"code": {code}}), err
}

// markApproved keeps Sweep from taking the client for one that nobody approved.
func (s *Server) markApproved(ctx context.Context, tx record.Tx, c *Client) (err error) {
	if c.Document {
		c.key, err = s.saveDocument(ctx, tx, *c)
	} else {
		err = row(ctx, tx, `UPDATE oauth.clients SET approved_at=$1 WHERE id=$2 RETURNING id`, []any{s.now(), c.key}, &c.key)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return &Refusal{Code: "invalid_client", Reason: "This app isn't registered here. Start again from the app."}
	}
	return err
}

// Deny returns where to send a user who said no.
func (s *Server) Deny(ctx context.Context, r Request, user int64) Answer {
	s.settings.OnEvent(ctx, Event{Kind: Denied, ClientID: r.Client.ID, ClientName: r.Client.Name, ClientSource: r.Client.Source(), UserID: user, Resource: s.resourceURL(r.Resource), Scopes: r.ScopeNames()})
	return s.answer(r.redirect, r.state, url.Values{"error": {"access_denied"}})
}
