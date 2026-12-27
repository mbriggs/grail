package oauth

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

// Access is who a request acts for, and what it may do.
type Access struct {
	// Both are zero at a resource for Machines, and only there.
	UserID, ConnectionID int64
	ClientID, ClientName string
	Scopes               []string

	resource Resource
	metadata string

	used, expires, issued int64
}

// Allows reports whether the user allowed a scope.
func (a Access) Allows(scope string) bool { return slices.Contains(a.Scopes, scope) }

// ErrToken means that an access token doesn't work. It doesn't say why.
var ErrToken = errors.New("oauth: the access token is wrong, expired or revoked")

// Authenticate checks an access token for the resource at a path. Protect does this
// for each request.
func (s *Server) Authenticate(ctx context.Context, path, token string) (Access, error) {
	resource, found := s.resource(s.settings.Issuer + path)
	if !found {
		return Access{}, errors.New("oauth: no resource is at " + path)
	}
	a, err := s.access(ctx, token)
	if err != nil {
		return Access{}, err
	}
	if a.resource.Path != resource.Path {
		return Access{}, ErrToken
	}
	if now := s.now(); a.ConnectionID != 0 && a.used < now-60 {
		if _, err := exec(ctx, s.settings.DB, `UPDATE oauth.connections SET used_at=$1 WHERE id=$2`, now, a.ConnectionID); err != nil {
			return Access{}, err
		}
	}
	return a, nil
}

// access finds what a token allows, wherever it works. A token for a user works only
// where users go, and a program's own only where Machines do.
func (s *Server) access(ctx context.Context, token string) (Access, error) {
	var a Access
	var address, scopes string
	err := row(ctx, s.settings.DB, `SELECT coalesce(n.id,0),coalesce(n.user_id,0),k.public_id,k.name,t.resource,t.scopes,coalesce(n.used_at,0),t.access_expires_at,t.created_at
 FROM oauth.tokens t JOIN oauth.clients k ON k.id=t.client_id LEFT JOIN oauth.connections n ON n.id=t.connection_id
 WHERE t.access_digest=$1 AND t.access_expires_at>$2 AND n.ended_at IS NULL AND (t.connection_id IS NOT NULL OR k.machine)`, []any{digest(token), s.now()},
		&a.ConnectionID, &a.UserID, &a.ClientID, &a.ClientName, &address, &scopes, &a.used, &a.expires, &a.issued)
	if errors.Is(err, sql.ErrNoRows) {
		return Access{}, ErrToken
	}
	if err != nil {
		return Access{}, err
	}
	resource, found := s.resource(address)
	if !found || resource.Machines != (a.ConnectionID == 0) {
		return Access{}, ErrToken
	}
	a.resource, a.metadata = resource, s.metadataURL(resource)
	if a.Scopes = resource.offered(strings.Fields(scopes)); len(a.Scopes) == 0 {
		return Access{}, ErrToken
	}
	if resource.Machines {
		return a, nil
	}
	if active, err := s.settings.Active(ctx, s.settings.DB, a.UserID); err != nil {
		return Access{}, err
	} else if !active {
		return Access{}, ErrToken
	}
	return a, nil
}

type accessKey struct{}

// Current is the access of a request that Protect let through.
func Current(ctx context.Context) (Access, bool) {
	a, ok := ctx.Value(accessKey{}).(Access)
	return a, ok
}

// Protect lets only requests with a token for the resource at a path reach next. Wrap
// the whole API in it, so that a new route can't be left open. It panics if there is
// no such resource.
//
//	app.API.Handle("/api/", server.Protect("/api", api))
func (s *Server) Protect(path string, next http.Handler) http.Handler {
	resource, found := s.resource(s.settings.Issuer + path)
	if !found {
		panic("oauth: no resource is at " + path)
	}
	metadata := s.metadataURL(resource)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, err := bearer(r)
		if err != nil {
			challenge(w, metadata, err.Code, nil)
			writeJSON(w, http.StatusBadRequest, err)
			return
		}
		if token == "" {
			challenge(w, metadata, "", resource.defaults())
			writeJSON(w, http.StatusUnauthorized, &Error{"invalid_token", "Send an access token."})
			return
		}
		a, failure := s.Authenticate(r.Context(), path, token)
		if errors.Is(failure, ErrToken) {
			challenge(w, metadata, "invalid_token", resource.defaults())
			writeJSON(w, http.StatusUnauthorized, &Error{"invalid_token", "The access token is wrong, expired or revoked."})
			return
		}
		if failure != nil {
			fail(w, r, failure)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), accessKey{}, a)))
	})
}

// bearer reads a token from the header alone. Addresses are logged, so one there is
// refused.
func bearer(r *http.Request) (string, *Error) {
	headers := r.Header.Values("Authorization")
	if len(headers) > 1 || r.URL.Query().Has("access_token") {
		return "", &Error{"invalid_request", "Send one access token, in the Authorization header."}
	}
	if len(headers) == 0 {
		return "", nil
	}
	scheme, token, _ := strings.Cut(headers[0], " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return "", nil
	}
	return strings.TrimSpace(token), nil
}

// challenge tells a client what went wrong, and where to get a better token. Every
// value here came from the application's own settings.
func challenge(w http.ResponseWriter, metadata, code string, scopes []string) {
	parts := []string{`resource_metadata="` + metadata + `"`}
	if code != "" {
		parts = append(parts, `error="`+code+`"`)
	}
	if len(scopes) > 0 {
		parts = append(parts, `scope="`+strings.Join(scopes, " ")+`"`)
	}
	w.Header().Set("WWW-Authenticate", "Bearer "+strings.Join(parts, ", "))
}

// Require is a Before filter for controllers behind Protect. It answers 403 unless the
// token has every scope, and names them all, so that a client asks its user once.
//
//	{Before: oauth.Require[*OrdersController]("orders.read")},
func Require[P any](scopes ...string) func(P, context.Context) (web.Response, error) {
	if len(scopes) == 0 {
		panic("oauth: Require needs a scope")
	}
	return func(_ P, ctx context.Context) (web.Response, error) {
		a, ok := Current(ctx)
		if !ok {
			return nil, errors.New("oauth: Require needs Protect around its routes")
		}
		if len(a.resource.offered(scopes)) != len(scopes) {
			return nil, errors.New("oauth: " + a.resource.Path + " doesn't declare each of " + strings.Join(scopes, ", "))
		}
		if !slices.ContainsFunc(scopes, func(scope string) bool { return !a.Allows(scope) }) {
			return nil, nil
		}
		wanted := a.resource.offered(append(slices.Clone(a.Scopes), scopes...))
		return func(w http.ResponseWriter) error {
			challenge(w, a.metadata, "insufficient_scope", wanted)
			return web.RenderJSON(&Error{"insufficient_scope", a.lacks(scopes)}, http.StatusForbidden)(w)
		}, nil
	}
}

func (a Access) lacks(scopes []string) string {
	if a.resource.Machines {
		return "This client needs " + strings.Join(scopes, ", ") + "."
	}
	return "The user has to allow " + strings.Join(scopes, ", ") + "."
}

// Forbid answers a request behind Protect that lacks scopes, and names them so that the
// client can ask its user. It reports false, and answers nothing, if no user could allow
// all of them here.
func Forbid(w http.ResponseWriter, r *http.Request, scopes ...string) bool {
	a, ok := Current(r.Context())
	if !ok || len(scopes) == 0 || len(a.resource.offered(scopes)) < len(scopes) {
		return false
	}
	challenge(w, a.metadata, "insufficient_scope", a.resource.offered(slices.Concat(a.Scopes, scopes)))
	writeJSON(w, http.StatusForbidden, &Error{"insufficient_scope", a.lacks(scopes)})
	return true
}

// refuse answers a client. One that failed to sign in with the header learns how to.
func refuse(w http.ResponseWriter, r *http.Request, who credentials, err error) {
	if refusal, ok := errors.AsType[*Error](err); ok && refusal.Code == "invalid_client" && who.basic {
		w.Header().Set("WWW-Authenticate", `Basic realm="oauth"`)
	}
	fail(w, r, err)
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.MarshalWrite(w, body) //nolint:errcheck // The client may have gone, and every body here can be written.
}

// fail answers a request that didn't work. A failure of the application's own stays in
// its reports.
func fail(w http.ResponseWriter, r *http.Request, err error) {
	if refusal, ok := errors.AsType[*Error](err); ok {
		status := http.StatusBadRequest
		// refuse sets it for a client that tried to sign in with the header.
		if w.Header().Get("WWW-Authenticate") != "" {
			status = http.StatusUnauthorized
		}
		writeJSON(w, status, refusal)
		return
	}
	report.Send(r.Context(), err, report.Options{Unhandled: true, Source: "oauth"})
	writeJSON(w, http.StatusInternalServerError, &Error{"server_error", "Something went wrong. Try again."})
}
