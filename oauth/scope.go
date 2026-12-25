package oauth

import (
	"regexp"
	"slices"
	"strings"
)

// scopeName is what RFC 6749 allows, without the colon-free URLs and quotes that would
// need escaping in a header.
var scopeName = regexp.MustCompile(`\A[A-Za-z0-9._:/*+-]+\z`)

// scopeList is empty unless one space separates each name, as RFC 6749 wants.
func scopeList(text string) []string {
	names := strings.Split(text, " ")
	if slices.ContainsFunc(names, func(name string) bool { return !scopeName.MatchString(name) }) {
		return nil
	}
	return names
}

func (r Resource) names() []string {
	names := make([]string, len(r.Scopes))
	for i, scope := range r.Scopes {
		names[i] = scope.Name
	}
	return names
}

// offered are the scopes that a resource still has, in its own order.
func (r Resource) offered(names []string) []string {
	return slices.DeleteFunc(r.names(), func(name string) bool { return !slices.Contains(names, name) })
}

func (r Resource) defaults() []string {
	var names []string
	for _, scope := range r.Scopes {
		if scope.Default {
			names = append(names, scope.Name)
		}
	}
	return names
}

func (r Resource) scopes(names []string) []Scope {
	return slices.DeleteFunc(slices.Clone(r.Scopes), func(scope Scope) bool { return !slices.Contains(names, scope.Name) })
}

// asked reads a client's scope field. Ones that the resource lacks are left out, as RFC
// 6749 allows, and naming none asks for the defaults.
func (r Resource) asked(text string, client Client) []string {
	names := r.defaults()
	if text != "" {
		names = scopeList(text)
	}
	if len(client.Scopes) > 0 {
		names = slices.DeleteFunc(names, func(name string) bool { return !slices.Contains(client.Scopes, name) })
	}
	return r.offered(names)
}
