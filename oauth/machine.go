package oauth

import (
	"context"
	"net/url"
	"slices"
	"strings"
)

// machineTokens gives a program a token for itself. It has no refresh token, since the
// program can always ask again.
func (s *Server) machineTokens(ctx context.Context, client Client, form url.Values) (Tokens, error) {
	if !client.Machine {
		return Tokens{}, &Error{"unauthorized_client", "This client can only act for a user."}
	}
	resource, err := s.machineResource(form.Get("resource"))
	if err != nil {
		return Tokens{}, err
	}
	scopes := resource.offered(client.Scopes)
	if len(scopes) == 0 {
		return Tokens{}, &Error{"invalid_target", "This client can't use that resource."}
	}
	if asked := form.Get("scope"); asked != "" {
		if scopes, err = narrowed(resource, scopes, asked, "This client can't have that."); err != nil {
			return Tokens{}, err
		}
	}
	now := s.now()
	made := Tokens{Access: secret(), Type: "Bearer", Seconds: seconds(s.settings.AccessLife), Scope: strings.Join(scopes, " ")}
	_, err = exec(ctx, s.settings.DB, `INSERT INTO oauth.tokens(client_id,resource,scopes,access_digest,access_expires_at,created_at) VALUES ($1,$2,$3,$4,$5,$6)`,
		client.key, s.resourceURL(resource), made.Scope, digest(made.Access), now+made.Seconds, now)
	if err != nil {
		return Tokens{}, err
	}
	return made, nil
}

// machineResource finds the resource that a program asked for. It can leave it out while
// there is only one.
func (s *Server) machineResource(address string) (Resource, error) {
	fits := slices.DeleteFunc(slices.Clone(s.settings.Resources), func(r Resource) bool {
		return !r.Machines || address != "" && s.resourceURL(r) != address
	})
	switch {
	case len(fits) == 1:
		return fits[0], nil
	case address == "" && len(fits) > 1:
		return Resource{}, &Error{"invalid_target", "Send the resource that the token is for."}
	}
	return Resource{}, &Error{"invalid_target", "No program can use that without a user."}
}

// narrowed are the scopes that a client asked for, if it can have each of them.
func narrowed(resource Resource, allowed []string, asked, refusal string) ([]string, error) {
	names := scopeList(asked)
	if len(names) == 0 {
		return nil, &Error{"invalid_scope", "Separate scopes with one space."}
	}
	if slices.ContainsFunc(names, func(name string) bool { return !slices.Contains(allowed, name) }) {
		return nil, &Error{"invalid_scope", refusal}
	}
	return resource.offered(names), nil
}
