// Package oauth is an OAuth 2.1 authorization server. It lets other programs act for
// an application's users, within the scopes that each user allowed.
//
// A Server checks requests and issues tokens. The application owns the page where a
// user approves a client, and wraps its API in Protect.
package oauth

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/web"
)

// Settings describe an application to its clients.
type Settings struct {
	DB record.DB
	// Issuer is the origin that people open, as in https://shop.example.
	Issuer string
	// Resources are what tokens are for. Each token works at one of them. A client that
	// names none gets the first for users, so add new ones at the end.
	Resources []Resource
	// Active reports whether clients may still act for a user. It runs for every
	// token that a client gets or uses. It isn't needed if every resource is for Machines.
	Active func(ctx context.Context, db record.DB, user int64) (bool, error)
	// Lock holds the user's row until tx ends, so that nothing else can hold it too. On
	// PostgreSQL that takes FOR UPDATE, not FOR SHARE. Whatever ends a user's access has
	// to hold the same row, or an approval can slip past it. It isn't needed if every
	// resource is for Machines.
	Lock func(ctx context.Context, tx record.Tx, user int64) error
	// Limits counts requests to the endpoints that anyone can call.
	Limits web.Counter
	// OnEvent hears what happened, after it commits. Nil logs it. It hears nothing from
	// inside a borrowed transaction, such as pg.WrapTx, which can't say when it commits.
	OnEvent func(context.Context, Event)
	// Registration lets any client add itself, as RFC 7591 describes.
	Registration bool
	// ClientDocuments lets a client use the address of a document about itself as its ID,
	// as draft-ietf-oauth-client-id-metadata-document describes. Turn it on once every
	// process runs a version that knows it.
	ClientDocuments bool
	// Introspection lets clients that name resources in Introspects ask about tokens, as
	// RFC 7662 describes. An API that runs as another service needs it.
	Introspection bool
	// AuthorizePath is the application's page. It defaults to /oauth/authorize.
	AuthorizePath string
	// AccessLife defaults to an hour, and RefreshLife to 30 days. A client that goes
	// unused for RefreshLife has to be approved again.
	AccessLife, RefreshLife time.Duration
	// Now defaults to time.Now.
	Now func() time.Time
}

// Resource is a part of the application that clients can use, such as /api.
type Resource struct {
	Path   string
	Scopes []Scope
	// Machines makes it a resource for programs that act for themselves. Only their
	// tokens work there, and theirs work nowhere else, so everywhere else Access has a
	// user.
	Machines bool
}

// Scope is something that a user can allow. Label says it to them, so a resource for
// Machines needs none.
type Scope struct {
	Name, Label string
	// Default scopes are asked for when a client names none.
	Default bool
}

const (
	codeLife   = 5 * time.Minute
	unusedLife = 24 * time.Hour
)

// Server issues and checks tokens. It is safe for concurrent use.
type Server struct {
	settings  Settings
	documents *documents
}

// New checks the settings.
func New(s Settings) (*Server, error) {
	people := slices.ContainsFunc(s.Resources, func(r Resource) bool { return !r.Machines })
	if s.DB == nil || s.Limits == nil || people && (s.Active == nil || s.Lock == nil) {
		return nil, errors.New("oauth: set DB, Active, Lock and Limits")
	}
	if err := checkIssuer(s.Issuer); err != nil {
		return nil, err
	}
	if err := checkResources(s.Resources); err != nil {
		return nil, err
	}
	if (s.Registration || s.ClientDocuments) && !people {
		return nil, errors.New("oauth: apps that add themselves act for users, so Registration and ClientDocuments need a resource for them")
	}
	s = s.withDefaults()
	if s.AccessLife < time.Second || s.RefreshLife < s.AccessLife {
		return nil, errors.New("oauth: AccessLife must be at least a second, and RefreshLife no shorter")
	}
	return &Server{settings: s, documents: newDocuments(nil)}, nil
}

func (s Settings) withDefaults() Settings {
	s.AuthorizePath = cmp.Or(s.AuthorizePath, "/oauth/authorize")
	s.AccessLife = cmp.Or(s.AccessLife, time.Hour)
	s.RefreshLife = cmp.Or(s.RefreshLife, 30*24*time.Hour)
	if s.Now == nil {
		s.Now = time.Now
	}
	if s.OnEvent == nil {
		s.OnEvent = logEvent
	}
	return s
}

func checkIssuer(issuer string) error {
	u, err := url.Parse(issuer)
	if err != nil || u.Host == "" || u.Scheme+"://"+u.Host != issuer || u.Scheme != "https" && !loopback(u) {
		return errors.New("oauth: Issuer must be an origin such as https://shop.example. Only a local one can use http")
	}
	return nil
}

func checkResources(resources []Resource) error {
	if len(resources) == 0 {
		return errors.New("oauth: declare at least one resource")
	}
	paths := map[string]bool{}
	for _, r := range resources {
		if !strings.HasPrefix(r.Path, "/") || strings.HasSuffix(r.Path, "/") || strings.ContainsAny(r.Path, "?#{} ") || paths[r.Path] {
			return fmt.Errorf("oauth: %q must be a path such as /api, listed once", r.Path)
		}
		paths[r.Path] = true
		names := map[string]bool{}
		for _, scope := range r.Scopes {
			if !scopeName.MatchString(scope.Name) || scope.Label == "" && !r.Machines || names[scope.Name] {
				return fmt.Errorf("oauth: the scope %q of %s needs a plain name, listed once, and a Label", scope.Name, r.Path)
			}
			names[scope.Name] = true
		}
		if len(names) == 0 {
			return fmt.Errorf("oauth: %s has no scopes", r.Path)
		}
	}
	return nil
}

func (s *Server) now() int64 { return s.settings.Now().Unix() }

func seconds(d time.Duration) int64 { return int64(d / time.Second) }

// ResourceURL names the resource at a path, as clients do.
func (s *Server) ResourceURL(path string) string { return s.settings.Issuer + path }

func (s *Server) resourceURL(r Resource) string { return s.settings.Issuer + r.Path }

// userResource finds what a client can ask a user for. Clients from before there was a
// choice send none, and get the first.
func (s *Server) userResource(address string) (Resource, bool) {
	i := slices.IndexFunc(s.settings.Resources, func(r Resource) bool {
		return !r.Machines && (address == "" || s.resourceURL(r) == address)
	})
	if i < 0 {
		return Resource{}, false
	}
	return s.settings.Resources[i], true
}

// resource finds one by its URL.
func (s *Server) resource(address string) (Resource, bool) {
	i := slices.IndexFunc(s.settings.Resources, func(r Resource) bool { return s.resourceURL(r) == address })
	if i < 0 {
		return Resource{}, false
	}
	return s.settings.Resources[i], true
}

// EventKind says what happened.
type EventKind string

const (
	ClientRegistered EventKind = "client_registered"
	Approved         EventKind = "approved"
	Denied           EventKind = "denied"
	// Revoked ends a connection at the request of its client or its user.
	Revoked EventKind = "revoked"
	// Reused ends a connection whose code or refresh token came back after use, which
	// means that somebody else may have a copy.
	Reused EventKind = "reused"
	// SecretReplaced means that a client got a new secret.
	SecretReplaced EventKind = "secret_replaced"
)

// Event is for an audit log. It never holds a code or a token.
type Event struct {
	Kind                 EventKind
	ClientID, ClientName string
	// ClientSource is how the application came to know the client.
	ClientSource         ClientSource
	UserID, ConnectionID int64
	// ActorID is who disconnected a client: its user, or somebody who may do that for
	// them. It is zero if the client did it, and for other events.
	ActorID  int64
	Resource string
	Scopes   []string
}

func logEvent(ctx context.Context, e Event) {
	slog.InfoContext(ctx, "oauth."+string(e.Kind), "client_id", e.ClientID, "client_name", e.ClientName, "client_source", string(e.ClientSource), "user_id", e.UserID,
		"actor_id", e.ActorID, "connection_id", e.ConnectionID, "resource", e.Resource, "scopes", e.Scopes)
}

// announce reports an event once tx commits. Inside a transaction that something else
// started, as in a test that rolls back, there is no way to tell.
func (s *Server) announce(ctx context.Context, tx record.Tx, e Event) error {
	ctx = context.WithoutCancel(ctx)
	err := tx.AfterCommit(func() { s.settings.OnEvent(ctx, e) })
	if errors.Is(err, record.ErrUnmanagedTransaction) {
		slog.WarnContext(ctx, "oauth: event left out, since the outer transaction can't say when it commits", "kind", string(e.Kind))
		return nil
	}
	return err
}

// secret is a code or token. Only its digest is saved.
func secret() string {
	raw := make([]byte, 32)
	rand.Read(raw)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func digest(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// named writes the tables of a query, as in oauth.tokens, the way that each engine
// calls them.
func named(db record.DB, query string) string {
	prefix := "grail_oauth."
	if db.Dialect() == arel.SQLite {
		prefix = "grail_oauth_"
	}
	return strings.ReplaceAll(query, "oauth.", prefix)
}

func row(ctx context.Context, db record.DB, query string, args []any, dest ...any) error {
	return record.ScanRow(ctx, db, named(db, query), args, dest...)
}

func exec(ctx context.Context, db record.DB, query string, args ...any) (int64, error) {
	return db.Exec(ctx, named(db, query), args...)
}

// locking holds the rows that a query reads. A SQLite transaction already has the only
// write lock.
func locking(db record.DB, query, tables string) string {
	if db.Dialect() == arel.SQLite {
		return query
	}
	return query + " FOR UPDATE OF " + tables
}
