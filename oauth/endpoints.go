package oauth

import (
	"errors"
	"mime"
	"net/http"
	"slices"
	"strconv"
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
	withSecret  = []string{"client_secret_basic", "client_secret_post"}
	signIns     = append([]string{"none"}, withSecret...)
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
	first, people := s.userResource("")
	if !people {
		first = s.settings.Resources[0]
	}
	public.HandleFunc("GET "+resourcePath, s.resourceMetadata(first))
	public.HandleFunc("POST "+tokenPath, s.limited(tokenLimit, s.token))
	public.HandleFunc("POST "+revokePath, s.limited(revokeLimit, s.revoke))
	if s.settings.Introspection {
		public.HandleFunc("POST "+introspectPath, s.limited(introspectLimit, s.introspect))
	}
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
	fields := map[string]any{"issuer": at, "token_endpoint": at + tokenPath, "revocation_endpoint": at + revokePath, "scopes_supported": scopes}
	methods, grants, responses := withSecret, []string{}, []string{}
	if _, people := s.userResource(""); people {
		methods, grants, responses = signIns, grantTypes, []string{"code"}
		fields["authorization_endpoint"], fields["response_modes_supported"] = at+s.settings.AuthorizePath, []string{"query"}
		fields["code_challenge_methods_supported"], fields["authorization_response_iss_parameter_supported"] = []string{"S256"}, true
	}
	if slices.ContainsFunc(s.settings.Resources, func(r Resource) bool { return r.Machines }) {
		grants = append(slices.Clone(grants), "client_credentials")
	}
	fields["grant_types_supported"], fields["response_types_supported"] = grants, responses
	fields["token_endpoint_auth_methods_supported"], fields["revocation_endpoint_auth_methods_supported"] = methods, methods
	if s.settings.Introspection {
		fields["introspection_endpoint"], fields["introspection_endpoint_auth_methods_supported"] = at+introspectPath, withSecret
	}
	if s.settings.Registration {
		fields["registration_endpoint"] = at + registerPath
	}
	if s.settings.ClientDocuments {
		fields["client_id_metadata_document_supported"] = true
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	writeJSON(w, http.StatusOK, fields)
}

// limited counts an address's requests.
func (s *Server) limited(limit web.RateLimit, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		address := web.RemoteNetwork(r)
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
			tooMany(w, limit)
			return
		}
		next(w, r)
	}
}

func tooMany(w http.ResponseWriter, limit web.RateLimit) {
	w.Header().Set("Retry-After", strconv.FormatInt(seconds(limit.Within), 10))
	writeJSON(w, http.StatusTooManyRequests, &Error{"too_many_requests", "Too many requests. Try again later."})
}

// readForm takes fields from the body alone, since addresses are logged, and says who
// sent them.
func readForm(w http.ResponseWriter, r *http.Request) (credentials, error) {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/x-www-form-urlencoded" || r.URL.RawQuery != "" {
		return credentials{}, &Error{"invalid_request", "Send the fields as a form, in the body."}
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if r.ParseForm() != nil {
		return credentials{}, &Error{"invalid_request", "The form is malformed or too large."}
	}
	if err := single(r.PostForm); err != nil {
		return credentials{}, err
	}
	return readCredentials(r)
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	who, err := readForm(w, r)
	var tokens Tokens
	if err == nil {
		tokens, err = s.tradeAs(r.Context(), who, r.PostForm)
	}
	if err != nil {
		refuse(w, r, who, err)
		return
	}
	writeJSON(w, http.StatusOK, tokens)
}

// revoke says nothing about a token that it doesn't know, as RFC 7009 asks.
func (s *Server) revoke(w http.ResponseWriter, r *http.Request) {
	who, err := readForm(w, r)
	if err == nil {
		err = s.revokeAs(r.Context(), who, r.PostForm)
	}
	if err != nil {
		refuse(w, r, who, err)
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
		s.settings.OnEvent(r.Context(), Event{Kind: ClientRegistered, ClientID: client.ID, ClientName: client.Name, ClientSource: client.Source()})
		writeJSON(w, http.StatusCreated, map[string]any{"client_id": client.ID, "client_id_issued_at": client.CreatedAt.Unix(), "client_name": client.Name,
			"redirect_uris": client.Redirects, "grant_types": grantTypes, "response_types": []string{"code"}, "token_endpoint_auth_method": "none"})
	}
}
