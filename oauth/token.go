package oauth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/mbriggs/grail/record"
)

// Error is why a client doesn't get what it asked for, as OAuth writes it.
type Error struct {
	Code        string `json:"error"`
	Description string `json:"error_description"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Description }

func invalidGrant(why string) error { return &Error{"invalid_grant", why} }

var errUnknownGrant = &Error{"invalid_grant", "The grant is unknown, expired or revoked."}

// Tokens are what a client gets for a code or a refresh token.
type Tokens struct {
	Access  string `json:"access_token"`
	Type    string `json:"token_type"`
	Seconds int64  `json:"expires_in"`
	// Refresh is empty for a program that acts for itself.
	Refresh string `json:"refresh_token,omitzero"`
	Scope   string `json:"scope"`
}

// connection is one approval, locked by whoever changes it.
type connection struct {
	id, clientKey, user  int64
	clientID, clientName string
	source               ClientSource
	resource, scopes     string
	ended                bool
	actor                int64
}

func (c connection) event(kind EventKind) Event {
	return Event{Kind: kind, ClientID: c.clientID, ClientName: c.clientName, ClientSource: c.source, UserID: c.user, ActorID: c.actor, ConnectionID: c.id, Resource: c.resource, Scopes: strings.Fields(c.scopes)}
}

func lockConnection(ctx context.Context, tx record.Tx, id int64) (connection, error) {
	c := connection{id: id}
	var client Client
	err := row(ctx, tx, locking(tx, `SELECT n.client_id,n.user_id,k.public_id,k.name,k.registered,k.document,n.resource,n.scopes,n.ended_at IS NOT NULL
 FROM oauth.connections n JOIN oauth.clients k ON k.id=n.client_id WHERE n.id=$1`, "n"), []any{id},
		&c.clientKey, &c.user, &c.clientID, &c.clientName, &client.Registered, &client.Document, &c.resource, &c.scopes, &c.ended)
	c.source = client.Source()
	return c, err
}

// end needs the connection locked.
func (s *Server) end(ctx context.Context, tx record.Tx, c connection, kind EventKind) error {
	n, err := exec(ctx, tx, `UPDATE oauth.connections SET ended_at=$1,end_reason=$2 WHERE id=$3 AND ended_at IS NULL`, s.now(), string(kind), c.id)
	if err != nil || n == 0 {
		return err
	}
	return s.announce(ctx, tx, c.event(kind))
}

// grant is a code or refresh token that a client gave.
type grant struct {
	id, connection      int64
	redirect, challenge string
	expires             int64
	used                bool
	code                bool
}

func findGrant(ctx context.Context, db record.DB, form url.Values) (grant, error) {
	var query, given string
	switch form.Get("grant_type") {
	case "authorization_code":
		given = form.Get("code")
		query = `SELECT id,connection_id,redirect_uri,challenge,expires_at,used_at IS NOT NULL FROM oauth.codes WHERE digest=$1`
	case "refresh_token":
		given = form.Get("refresh_token")
		query = `SELECT id,connection_id,'','',refresh_expires_at,refreshed_at IS NOT NULL FROM oauth.tokens WHERE refresh_digest=$1 AND connection_id IS NOT NULL`
	case "":
		return grant{}, &Error{"invalid_request", "Send grant_type."}
	default:
		return grant{}, &Error{"unsupported_grant_type", "Send grant_type authorization_code, refresh_token or client_credentials."}
	}
	if given == "" {
		return grant{}, &Error{"invalid_request", "Send the code or refresh_token."}
	}
	g := grant{code: form.Get("grant_type") == "authorization_code"}
	err := row(ctx, db, query, []any{digest(given)}, &g.id, &g.connection, &g.redirect, &g.challenge, &g.expires, &g.used)
	if errors.Is(err, sql.ErrNoRows) {
		err = errUnknownGrant
	}
	return g, err
}

// single refuses a repeated field, which two readers could understand differently.
func single(form url.Values) error {
	for _, values := range form {
		if len(values) > 1 {
			return &Error{"invalid_request", "Send each field once."}
		}
	}
	return nil
}

// Trade gives a client tokens for a code or a refresh token, which works once. If one
// comes back after that, somebody else may have a copy, so the connection ends. A
// refresh token can be sent again for a minute, in case the reply got lost. A Machine
// client gets one for itself. The form has the client's ID, and its secret if it has
// one. Trade fails with an Error for the client.
func (s *Server) Trade(ctx context.Context, form url.Values) (Tokens, error) {
	if err := single(form); err != nil {
		return Tokens{}, err
	}
	return s.tradeAs(ctx, formCredentials(form), form)
}

func (s *Server) tradeAs(ctx context.Context, who credentials, form url.Values) (Tokens, error) {
	client, err := s.signIn(ctx, who)
	if err != nil {
		return Tokens{}, err
	}
	if form.Get("grant_type") == "client_credentials" {
		return s.machineTokens(ctx, client, form)
	}
	given, err := findGrant(ctx, s.settings.DB, form)
	if err != nil {
		return Tokens{}, err
	}
	var tokens Tokens
	var refusal *Error
	err = s.settings.DB.Transaction(ctx, func(tx record.Tx) error {
		tokens, err = s.trade(ctx, tx, client, given.connection, form)
		// Commit what a refusal changed.
		if errors.As(err, &refusal) {
			return nil
		}
		return err
	})
	if err == nil && refusal != nil {
		err = refusal
	}
	return tokens, err
}

func (s *Server) trade(ctx context.Context, tx record.Tx, client Client, id int64, form url.Values) (Tokens, error) {
	c, err := lockConnection(ctx, tx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Tokens{}, errUnknownGrant
	}
	if err != nil {
		return Tokens{}, err
	}
	// Another request may have used it before the lock.
	g, err := findGrant(ctx, tx, form)
	if err != nil {
		return Tokens{}, err
	}
	// The application may have taken the resource away since, or given it to Machines.
	if _, found := s.userResource(c.resource); c.ended || !found {
		return Tokens{}, errUnknownGrant
	}
	// Check first, so that somebody who only saw an old code can't end the connection.
	if err = g.check(c, client, form); err != nil {
		return Tokens{}, err
	}
	if err = s.once(ctx, tx, c, g); err != nil {
		return Tokens{}, err
	}
	if g.expires <= s.now() {
		return Tokens{}, errUnknownGrant
	}
	active, err := s.settings.Active(ctx, tx, c.user)
	if err != nil {
		return Tokens{}, err
	}
	if !active {
		return Tokens{}, errUnknownGrant
	}
	scopes, err := s.narrow(c, g, form)
	if err != nil {
		return Tokens{}, err
	}
	if err := s.spend(ctx, tx, g); err != nil {
		return Tokens{}, err
	}
	return s.issue(ctx, tx, c, g, scopes)
}

// retryLife is how long a used refresh token still works. Replies get lost, and two
// windows of a client can refresh at once.
const retryLife = time.Minute

// once ends the connection if a grant was used before. A refresh token can come back
// for a minute, until one of its replacements is refreshed, which ends the others. So
// if one went to a thief, whoever refreshes second gives it away.
func (s *Server) once(ctx context.Context, tx record.Tx, c connection, g grant) error {
	if !g.used {
		return nil
	}
	if !g.code {
		var again bool
		err := row(ctx, tx, `SELECT EXISTS (SELECT 1 FROM oauth.tokens t JOIN oauth.tokens old ON old.id=t.previous_id
 WHERE t.connection_id=$1 AND old.id=$2 AND old.refreshed_at>$3 AND t.refreshed_at IS NULL)`, []any{c.id, g.id, s.now() - seconds(retryLife)}, &again)
		if err != nil || again {
			return err
		}
	}
	if err := s.end(ctx, tx, c, Reused); err != nil {
		return err
	}
	return invalidGrant("It was already used, so the app is disconnected.")
}

// verifiers are as long as RFC 7636 wants, so that nobody can guess one.
var verifiers = regexp.MustCompile(`\A[A-Za-z0-9._~-]{43,128}\z`)

func (g grant) check(c connection, client Client, form url.Values) error {
	if client.key != c.clientKey {
		return invalidGrant("It was given to another client.")
	}
	if !g.code {
		return nil
	}
	// OAuth 2.1 leaves this field out, since the verifier does its job. OAuth 2.0 clients send it.
	if form.Has("redirect_uri") {
		if redirect, err := parseRedirect(form.Get("redirect_uri")); err != nil || redirect.String() != g.redirect {
			return invalidGrant("The redirect_uri isn't the one that the code was sent to.")
		}
	}
	verifier := form.Get("code_verifier")
	sum := sha256.Sum256([]byte(verifier))
	if !verifiers.MatchString(verifier) || subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(g.challenge)) != 1 {
		return invalidGrant("The code_verifier is wrong.")
	}
	return nil
}

// narrow returns the scopes for a new token. A client can ask for fewer than its user
// allowed, and still have them all the next time.
func (s *Server) narrow(c connection, g grant, form url.Values) ([]string, error) {
	if target := form.Get("resource"); target != "" && target != c.resource {
		return nil, &Error{"invalid_target", "The user didn't allow that resource."}
	}
	allowed := s.offered(c.resource, strings.Fields(c.scopes))
	if len(allowed) == 0 {
		return nil, errUnknownGrant
	}
	// Only a refresh can ask for less. A code already has the scopes that the user chose.
	asked := form.Get("scope")
	if g.code || asked == "" {
		return allowed, nil
	}
	resource, _ := s.resource(c.resource)
	return narrowed(resource, allowed, asked, "The user didn't allow that.")
}

// offered leaves out scopes that the application has taken away since.
func (s *Server) offered(address string, names []string) []string {
	resource, found := s.resource(address)
	if !found || resource.Machines {
		return nil
	}
	return resource.offered(names)
}

// spend uses up a grant. A refresh also ends the access token before it, and any others
// that came from the same refresh token.
func (s *Server) spend(ctx context.Context, tx record.Tx, g grant) error {
	if g.used {
		return nil
	}
	query := `UPDATE oauth.tokens SET refreshed_at=$1,access_expires_at=CASE WHEN access_expires_at>$1 THEN $1 ELSE access_expires_at END WHERE connection_id=$2 AND refreshed_at IS NULL`
	id := g.connection
	if g.code {
		query, id = `UPDATE oauth.codes SET used_at=$1 WHERE id=$2`, g.id
	}
	_, err := exec(ctx, tx, query, s.now(), id)
	return err
}

func (s *Server) issue(ctx context.Context, tx record.Tx, c connection, g grant, scopes []string) (Tokens, error) {
	now := s.now()
	if _, err := exec(ctx, tx, `UPDATE oauth.connections SET used_at=$1 WHERE id=$2`, now, c.id); err != nil {
		return Tokens{}, err
	}
	var previous *int64
	if !g.code {
		previous = &g.id
	}
	made := Tokens{Access: secret(), Type: "Bearer", Seconds: seconds(s.settings.AccessLife), Refresh: secret(), Scope: strings.Join(scopes, " ")}
	_, err := exec(ctx, tx, `INSERT INTO oauth.tokens(connection_id,client_id,resource,scopes,access_digest,access_expires_at,refresh_digest,refresh_expires_at,created_at,previous_id)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, c.id, c.clientKey, c.resource, made.Scope, digest(made.Access), now+made.Seconds, digest(made.Refresh), now+seconds(s.settings.RefreshLife), now, previous)
	if err != nil {
		return Tokens{}, err
	}
	return made, nil
}

// Revoke ends the token in a form, at its client's request. A refresh token ends the
// connection, and so any token that replaced it. It does nothing for a token that isn't
// the client's. The form has the client's ID, and its secret if it has one.
func (s *Server) Revoke(ctx context.Context, form url.Values) error {
	if err := single(form); err != nil {
		return err
	}
	return s.revokeAs(ctx, formCredentials(form), form)
}

func (s *Server) revokeAs(ctx context.Context, who credentials, form url.Values) error {
	client, err := s.signIn(ctx, who)
	if err != nil {
		return err
	}
	token := form.Get("token")
	if token == "" {
		return &Error{"invalid_request", "Send the token."}
	}
	var id *int64
	var refresh bool
	err = row(ctx, s.settings.DB, `SELECT t.connection_id,coalesce(t.refresh_digest=$1,false) FROM oauth.tokens t
 WHERE t.client_id=$2 AND (t.refresh_digest=$1 OR t.access_digest=$1)`, []any{digest(token), client.key}, &id, &refresh)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if id == nil || !refresh {
		_, err := exec(ctx, s.settings.DB, `UPDATE oauth.tokens SET access_expires_at=$1 WHERE access_digest=$2 AND access_expires_at>$1`, s.now(), digest(token))
		return err
	}
	return s.settings.DB.Transaction(ctx, func(tx record.Tx) error {
		c, err := lockConnection(ctx, tx, *id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return s.end(ctx, tx, c, Revoked)
	})
}
