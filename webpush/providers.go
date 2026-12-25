package webpush

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"

	"github.com/mbriggs/grail/publichttp"
)

// Providers accepts HTTPS endpoints on port 443 at the listed domains
// and their subdomains. An empty list permits no providers.
type Providers struct {
	Resolver publichttp.Transport
	// Transport optionally accepts the encrypted request and approved
	// address, for example to capture a delivery in a test. It must close
	// the body. Leave nil for pinned HTTPS delivery without redirects.
	Transport func(*http.Request, netip.Addr) error
	Domains   []string
}

var errEndpoint = errors.New("webpush: invalid endpoint")

func parseEndpoint(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.Contains(raw, "#") {
		return nil, errEndpoint
	}
	return u, nil
}

// Resolve checks the endpoint and selects a public address. Sender.Send repeats
// this before each delivery. Errors omit the subscription URL.
func (p Providers) Resolve(ctx context.Context, endpoint string) (netip.Addr, error) {
	host, err := p.host(endpoint)
	if err != nil {
		return netip.Addr{}, err
	}
	ip, err := p.Resolver.Resolve(ctx, host)
	if err != nil {
		if ctx.Err() != nil {
			return netip.Addr{}, ctx.Err()
		}
		return netip.Addr{}, errors.New("webpush: provider lookup failed")
	}
	return ip, nil
}

// Check accepts an endpoint at one of the domains without looking up its address. Use
// it when a browser registers. The name could still lead to a private address, so
// deliver only through Sender.Send, which looks it up.
func (p Providers) Check(endpoint string) error {
	_, err := p.host(endpoint)
	return err
}

// hostname is dot-separated labels, so nothing is saved that no name server could find.
var hostname = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

func (p Providers) host(endpoint string) (string, error) {
	u, err := parseEndpoint(endpoint)
	if err != nil || strings.HasSuffix(u.Host, ":") || (u.Port() != "" && u.Port() != "443") {
		return "", errEndpoint
	}
	host := strings.ToLower(u.Hostname())
	if !hostname.MatchString(host) {
		return "", errEndpoint
	}
	for _, domain := range p.Domains {
		domain = strings.ToLower(domain)
		if domain != "" && (host == domain || strings.HasSuffix(host, "."+domain)) {
			return host, nil
		}
	}
	return "", errEndpoint
}
