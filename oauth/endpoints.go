package oauth

import (
	"errors"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mbriggs/grail/web"
)

const (
	metadataPath = "/.well-known/oauth-authorization-server"
	resourcePath = "/.well-known/oauth-protected-resource"
	tokenPath    = "/oauth/token" //nolint:gosec // An address, not a credential.
	revokePath   = "/oauth/revoke"
	registerPath = "/oauth/register"

	maxBody = 16 << 10
)

var (
	grantTypes  = []string{"authorization_code", "refresh_token"}
	noSecret    = []string{"none"}
	tokenLimit  = web.RateLimit{Scope: "oauth-token", Max: 60, Within: time.Minute}
	revokeLimit = web.RateLimit{Scope: "oauth-revoke", Max: 60, Within: time.Minute}
	clientLimit = web.RateLimit{Scope: "oauth-register", Max: 20, Within: time.Hour}
)

// Mount adds the endpoints that clients call. Use web.App's Public mux, since clients
// have no session or form token. The application's own page is at AuthorizePath.
func (s *Server) Mount(public *http.ServeMux) {
	public.HandleFunc("GET "+metadataPath, s.serverMetadata)
	for _, r := range s.settings.Resources {
		public.HandleFunc("GET "+resourcePath+r.Path, s.resourceMetadata(r))
	}
	if len(s.settings.Resources) == 1 {
		public.HandleFunc("GET "+resourcePath, s.resourceMetadata(s.settings.Resources[0]))
	}
	public.HandleFunc("POST "+tokenPath, s.limited(tokenLimit, s.token))
	public.HandleFunc("POST "+revokePath, s.limited(revokeLimit, s.revoke))
	if s.settings.Registration {
		public.HandleFunc("POST "+registerPath, s.limited(clientLimit, s.register))
	}
}

func (s *Server) metadataURL(r Resource) string { return s.settings.Issuer + resourcePath + r.Path }

func (s *Server) resourceMetadata(r Resource) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=300")
		writeJSON(w, http.StatusOK, map[string]any{"resource": s.resourceURL(r), "authorization_servers": []string{s.settings.Issuer},
			"scopes_supported": r.names(), "bearer_methods_supported": []string{"header"}})
	}
}

func (s *Server) serverMetadata(w http.ResponseWriter, _ *http.Request) {
	var scopes []string
	for _, r := range s.settings.Resources {
		for _, name := range r.names() {
			if !slices.Contains(scopes, name) {
				scopes = append(scopes, name)
			}
		}
	}
	at := s.settings.Issuer
	fields := map[string]any{"issuer": at, "authorization_endpoint": at + s.settings.AuthorizePath, "token_endpoint": at + tokenPath, "revocation_endpoint": at + revokePath,
		"scopes_supported": scopes, "response_types_supported": []string{"code"}, "response_modes_supported": []string{"query"}, "grant_types_supported": grantTypes,
		"token_endpoint_auth_methods_supported": noSecret, "revocation_endpoint_auth_methods_supported": noSecret,
		"code_challenge_methods_supported": []string{"S256"}, "authorization_response_iss_parameter_supported": true}
	if s.settings.Registration {
		fields["registration_endpoint"] = at + registerPath
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	writeJSON(w, http.StatusOK, fields)
}

// limited counts an address's requests.
func (s *Server) limited(limit web.RateLimit, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		address := web.RemoteIP(r)
		if address == "" {
			fail(w, r, errors.New("oauth: can't limit a request without an address. Behind a proxy on a socket, name it with TrustProxies"))
			return
		}
		allowed, err := limit.Allow(r.Context(), s.settings.Limits, address)
		if err != nil {
			fail(w, r, err)
			return
		}
		if !allowed {
			w.Header().Set("Retry-After", strconv.FormatInt(seconds(limit.Within), 10))
			writeJSON(w, http.StatusTooManyRequests, &Error{"too_many_requests", "Too many requests. Try again later."})
			return
		}
		next(w, r)
	}
}

// readForm takes fields from the body alone, since addresses are logged.
func readForm(w http.ResponseWriter, r *http.Request) error {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/x-www-form-urlencoded" || r.URL.RawQuery != "" {
		return &Error{"invalid_request", "Send the fields as a form, in the body."}
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if r.ParseForm() != nil {
		return &Error{"invalid_request", "The form is malformed or too large."}
	}
	// No client has a secret yet, so one that sends a secret is confused about who it is.
	// Some libraries send an empty one, or the access token that they are revoking.
	if scheme, _, _ := strings.Cut(r.Header.Get("Authorization"), " "); scheme != "" && !strings.EqualFold(scheme, "Bearer") {
		w.Header().Set("WWW-Authenticate", `Basic realm="oauth"`)
		return &Error{"invalid_client", "This client has no secret. Send client_id alone."}
	}
	if r.PostForm.Get("client_secret") != "" {
		return &Error{"invalid_client", "This client has no secret. Send client_id alone."}
	}
	return single(r.PostForm)
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	if err := readForm(w, r); err != nil {
		fail(w, r, err)
		return
	}
	tokens, err := s.Trade(r.Context(), r.PostForm)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, tokens)
}

// revoke says nothing about a token that it doesn't know, as RFC 7009 asks.
func (s *Server) revoke(w http.ResponseWriter, r *http.Request) {
	err := readForm(w, r)
	if err == nil {
		err = s.Revoke(r.Context(), r.PostForm.Get("client_id"), r.PostForm.Get("token"))
	}
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, struct{}{})
}

type registration struct {
	Name      string   `json:"client_name"`
	Redirects []string `json:"redirect_uris"`
	Grants    []string `json:"grant_types"`
	Responses []string `json:"response_types"`
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	bad := func(why string) { fail(w, r, &Error{"invalid_client_metadata", why}) }
	asked, err := web.ReadJSON[registration](r, maxBody)
	if err != nil {
		bad("Send one small JSON object with the fields of RFC 7591.")
		return
	}
	if slices.ContainsFunc(asked.Grants, func(grant string) bool { return !slices.Contains(grantTypes, grant) }) ||
		slices.ContainsFunc(asked.Responses, func(kind string) bool { return kind != "code" }) {
		bad("Only the authorization_code and refresh_token grants, and the code response, are offered.")
		return
	}
	client, err := s.addClient(r.Context(), Client{Name: asked.Name, Redirects: asked.Redirects, Registered: true})
	switch {
	case errors.Is(err, ErrRedirect):
		fail(w, r, &Error{"invalid_redirect_uri", err.Error()})
	case errors.Is(err, ErrName):
		bad(err.Error())
	case err != nil:
		fail(w, r, err)
	default:
		s.settings.OnEvent(r.Context(), Event{Kind: ClientRegistered, ClientID: client.ID, ClientName: client.Name})
		writeJSON(w, http.StatusCreated, map[string]any{"client_id": client.ID, "client_id_issued_at": client.CreatedAt.Unix(), "client_name": client.Name,
			"redirect_uris": client.Redirects, "grant_types": grantTypes, "response_types": []string{"code"}, "token_endpoint_auth_method": "none"})
	}
}
