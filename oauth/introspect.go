package oauth

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

const introspectPath = "/oauth/introspect"

var (
	// A service may ask once for each request that it gets.
	introspectLimit = web.RateLimit{Scope: "oauth-introspect", Max: 3000, Within: time.Minute}
	strangerLimit   = web.RateLimit{Scope: "oauth-introspect-failed", Max: 60, Within: time.Minute}
)

// introspection describes a token, as RFC 7662 writes it.
type introspection struct {
	Active   bool   `json:"active"`
	Scope    string `json:"scope,omitzero"`
	ClientID string `json:"client_id,omitzero"`
	// Subject is missing for a token without a user.
	Subject  string `json:"sub,omitzero"`
	Audience string `json:"aud,omitzero"`
	Issuer   string `json:"iss,omitzero"`
	Type     string `json:"token_type,omitzero"`
	Expires  int64  `json:"exp,omitzero"`
	Issued   int64  `json:"iat,omitzero"`
}

// describe tells a service about an access token for one of its resources. Of any other
// token it says only that it isn't active. Asking doesn't count as using the token.
func (s *Server) describe(ctx context.Context, client Client, form url.Values) (introspection, error) {
	if len(client.Introspects) == 0 {
		return introspection{}, &Error{"unauthorized_client", "This client can't check tokens."}
	}
	token := form.Get("token")
	if token == "" {
		return introspection{}, &Error{"invalid_request", "Send the token."}
	}
	a, err := s.access(ctx, token)
	if errors.Is(err, ErrToken) || err == nil && !slices.Contains(client.Introspects, a.resource.Path) {
		return introspection{}, nil
	}
	if err != nil {
		return introspection{}, err
	}
	about := introspection{Active: true, Scope: strings.Join(a.Scopes, " "), ClientID: a.ClientID, Audience: s.resourceURL(a.resource),
		Issuer: s.settings.Issuer, Type: "Bearer", Expires: a.expires, Issued: a.issued}
	if a.UserID != 0 {
		about.Subject = strconv.FormatInt(a.UserID, 10)
	}
	return about, nil
}

func (s *Server) introspect(w http.ResponseWriter, r *http.Request) {
	ctx, address := r.Context(), web.RemoteNetwork(r)
	// Whoever failed too often waits, even with the right secret, or it would tell them
	// that they guessed it.
	err := strangerLimit.Check(ctx, s.settings.Limits, address)
	if _, busy := errors.AsType[*web.ThrottleError](err); busy {
		tooMany(w, strangerLimit)
		return
	}
	var who credentials
	if err == nil {
		who, err = readForm(w, r)
	}
	var client Client
	if err == nil {
		client, err = s.signIn(ctx, who)
	}
	var about introspection
	if err == nil {
		about, err = s.describe(ctx, client, r.PostForm)
	}
	if refusal, ok := errors.AsType[*Error](err); ok && slices.Contains([]string{"invalid_client", "unauthorized_client"}, refusal.Code) {
		if countErr := strangerLimit.Record(ctx, s.settings.Limits, address); countErr != nil {
			report.Send(ctx, countErr, report.Options{Source: "oauth"})
		}
		who.basic = true // RFC 7662 wants a 401 here, even for a secret in the form.
	}
	if err != nil {
		refuse(w, r, who, err)
		return
	}
	writeJSON(w, http.StatusOK, about)
}
