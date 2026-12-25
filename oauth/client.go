package oauth

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mbriggs/grail/record"
)

// Client is a program that can ask users to let it in. None has a
// secret, so PKCE proves that whoever trades a code is who asked for it.
type Client struct {
	key int64
	// ID is what the client calls itself.
	ID, Name  string
	Redirects []string
	// Scopes limit what it can ask for. An empty list allows any.
	Scopes []string
	// Trusted lets the application skip its approval page.
	Trusted bool
	// Registered means that the client added itself, so its name proves nothing.
	Registered bool
	CreatedAt  time.Time
}

// NewClient is a client that the application adds.
type NewClient struct {
	Name              string
	Redirects, Scopes []string
	Trusted           bool
}

// ErrName means that a client's name can't be used.
var ErrName = errors.New("the name must be at most 100 characters")

// AddClient saves a client and gives it an ID.
func (s *Server) AddClient(ctx context.Context, c NewClient) (Client, error) {
	for _, name := range c.Scopes {
		if !slices.ContainsFunc(s.settings.Resources, func(r Resource) bool { return slices.Contains(r.names(), name) }) {
			return Client{}, errors.New("oauth: no resource has the scope " + name)
		}
	}
	return s.addClient(ctx, Client{Name: c.Name, Redirects: c.Redirects, Scopes: c.Scopes, Trusted: c.Trusted})
}

func (s *Server) addClient(ctx context.Context, c Client) (Client, error) {
	if c.Name = plainName(c.Name); utf8.RuneCountInString(c.Name) > 100 {
		return Client{}, ErrName
	}
	if len(c.Redirects) == 0 || len(c.Redirects) > maxRedirects {
		return Client{}, ErrRedirect
	}
	for _, redirect := range c.Redirects {
		u, err := parseRedirect(redirect)
		if err != nil {
			return Client{}, err
		}
		if c.Trusted && loopback(u) {
			return Client{}, errors.New("oauth: any program on a user's computer can use a local redirect, so its client can't be trusted")
		}
	}
	c.ID, c.CreatedAt = secret(), time.Unix(s.now(), 0)
	err := row(ctx, s.settings.DB, `INSERT INTO oauth.clients(public_id,name,redirect_uris,scopes,trusted,registered,created_at)
 VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id`,
		[]any{c.ID, c.Name, strings.Join(c.Redirects, "\n"), strings.Join(c.Scopes, " "), c.Trusted, c.Registered, s.now()}, &c.key)
	return c, err
}

// plainName leaves out what can't be seen, which could hide or reorder what the
// approval page says.
func plainName(name string) string {
	name = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(name, ""))), " ")
	if name == "" {
		return "Unnamed app"
	}
	return name
}

// Hosts are where a client has codes sent, for people to read.
func (c Client) Hosts() []string {
	var hosts []string
	for _, raw := range c.Redirects {
		u, err := parseRedirect(raw)
		if err != nil {
			continue
		}
		host := hostOf(u)
		if loopback(u) {
			host += " (this computer)"
		}
		if !slices.Contains(hosts, host) {
			hosts = append(hosts, host)
		}
	}
	return hosts
}

func (c Client) allows(redirect *url.URL) bool {
	return slices.ContainsFunc(c.Redirects, func(raw string) bool {
		registered, err := parseRedirect(raw)
		return err == nil && sameRedirect(registered, redirect)
	})
}

// clientID is how secret writes one. PostgreSQL fails on text such as a zero byte, so
// anything else has to stop here.
var clientID = regexp.MustCompile(`\A[A-Za-z0-9_-]{43}\z`)

func findClient(ctx context.Context, db record.DB, id string) (Client, error) {
	if !clientID.MatchString(id) {
		return Client{}, sql.ErrNoRows
	}
	c := Client{ID: id}
	var redirects, scopes string
	var created int64
	err := row(ctx, db, `SELECT id,name,redirect_uris,scopes,trusted,registered,created_at FROM oauth.clients WHERE public_id=$1`, []any{id},
		&c.key, &c.Name, &redirects, &scopes, &c.Trusted, &c.Registered, &created)
	c.Redirects, c.Scopes, c.CreatedAt = strings.Fields(redirects), strings.Fields(scopes), time.Unix(created, 0)
	return c, err
}
