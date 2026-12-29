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

// Client is a program that can ask users to let it in, or that acts for itself. PKCE
// proves that whoever trades a code is who asked for it, with a secret or without.
type Client struct {
	key int64
	// ID is what the client calls itself.
	ID, Name  string
	Redirects []string
	// Scopes limit what it can ask for. An empty list allows any.
	Scopes []string
	// Trusted lets the application skip its approval page. Only a Confidential client is
	// ever Trusted, whatever an earlier version saved.
	Trusted bool
	// Registered means that the client added itself, so its name proves nothing.
	Registered bool
	// Document means that the client's ID is the address of a document with its name and
	// redirects. Site is who published that.
	Document bool
	// Confidential clients sign in with a secret. ReplaceSecret makes it.
	Confidential bool
	// Machine clients act for themselves, at resources for Machines.
	Machine bool
	// Introspects are the paths of the resources whose tokens it can ask about.
	Introspects []string
	CreatedAt   time.Time
}

// NewClient is a client that the application adds.
type NewClient struct {
	Name              string
	Redirects, Scopes []string
	Trusted           bool
	// Confidential is for a client that can keep a secret, such as another server. It
	// can't sign in until ReplaceSecret gives it one.
	Confidential bool
	// Machine is for a program without a user, such as a nightly export. It has a secret,
	// no Redirects, and names every scope that it can have.
	Machine bool
	// Introspects are the paths of resources that the client serves, such as /api, so
	// that it can check the tokens it gets. It has a secret, and needs no Redirects.
	Introspects []string
}

// ErrName means that a client's name can't be used.
var ErrName = errors.New("the name must be at most 100 characters")

// AddClient saves a client and gives it an ID.
func (s *Server) AddClient(ctx context.Context, c NewClient) (Client, error) {
	if err := s.checkClient(c); err != nil {
		return Client{}, err
	}
	return s.addClient(ctx, Client{Name: c.Name, Redirects: c.Redirects, Scopes: c.Scopes, Trusted: c.Trusted,
		Confidential: c.Confidential || c.Machine || len(c.Introspects) > 0, Machine: c.Machine, Introspects: c.Introspects})
}

func (s *Server) checkClient(c NewClient) error {
	for _, name := range c.Scopes {
		if !slices.ContainsFunc(s.settings.Resources, func(r Resource) bool { return r.Machines == c.Machine && slices.Contains(r.names(), name) }) {
			return errors.New("oauth: no resource for this kind of client has the scope " + name)
		}
	}
	if c.Machine && (len(c.Scopes) == 0 || len(c.Redirects) > 0 || c.Trusted) {
		return errors.New("oauth: a Machine client names its scopes, and no user approves it, so it has no Redirects and isn't Trusted")
	}
	if c.Trusted && !c.Confidential {
		return errors.New("oauth: a Trusted client must be Confidential. Nobody is asked when it connects, so without a secret anyone with a user's session could get lasting access in its name")
	}
	if len(c.Introspects) > 0 && !s.settings.Introspection {
		return errors.New("oauth: set Settings.Introspection, so that a client can use Introspects")
	}
	for _, path := range c.Introspects {
		if !slices.ContainsFunc(s.settings.Resources, func(r Resource) bool { return r.Path == path }) {
			return errors.New("oauth: no resource is at " + path)
		}
	}
	return nil
}

// Site is the host that a client's document came from, such as claude.ai, or empty for
// other clients. It answers for the name and the redirects, not for the program that
// asks: any program on a user's computer can use a client with a local redirect.
func (c Client) Site() string {
	if u, ok := documentURL(c.ID); ok && c.Document {
		return u.Host
	}
	return ""
}

// ClientSource is how an application came to know a client.
type ClientSource string

const (
	// Added clients come from AddClient.
	Added ClientSource = "added"
	// SelfRegistered clients used Settings.Registration.
	SelfRegistered ClientSource = "registered"
	// FromDocument clients used Settings.ClientDocuments.
	FromDocument ClientSource = "document"
)

// Source is how the application came to know the client.
func (c Client) Source() ClientSource {
	switch {
	case c.Document:
		return FromDocument
	case c.Registered:
		return SelfRegistered
	}
	return Added
}

// asksUsers reports whether a client needs somewhere to send people back to.
func (c Client) asksUsers() bool { return !c.Machine && len(c.Introspects) == 0 }

func (s *Server) addClient(ctx context.Context, c Client) (Client, error) {
	if c.Name = plainName(c.Name); utf8.RuneCountInString(c.Name) > 100 {
		return Client{}, ErrName
	}
	if len(c.Redirects) == 0 && c.asksUsers() || len(c.Redirects) > maxRedirects {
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
	err := row(ctx, s.settings.DB, `INSERT INTO oauth.clients(public_id,name,redirect_uris,scopes,trusted,registered,confidential,machine,introspects,created_at)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING id`,
		[]any{c.ID, c.Name, strings.Join(c.Redirects, "\n"), strings.Join(c.Scopes, " "), c.Trusted, c.Registered, c.Confidential, c.Machine, strings.Join(c.Introspects, " "), s.now()}, &c.key)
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

func plainID(id string) bool {
	_, document := documentURL(id)
	return document || clientID.MatchString(id)
}

// saveDocument keeps a client that a user approves, or what its document says by now.
func (s *Server) saveDocument(ctx context.Context, tx record.Tx, c Client) (key int64, err error) {
	err = row(ctx, tx, `INSERT INTO oauth.clients AS k (public_id,name,redirect_uris,scopes,trusted,registered,document,created_at,approved_at)
 VALUES ($1,$2,$3,$4,false,false,true,$5,$5)
 ON CONFLICT (public_id) DO UPDATE SET name=excluded.name,redirect_uris=excluded.redirect_uris,scopes=excluded.scopes,approved_at=excluded.approved_at
 WHERE k.document RETURNING id`, []any{c.ID, c.Name, strings.Join(c.Redirects, "\n"), strings.Join(c.Scopes, " "), s.now()}, &key)
	return key, err
}

func findClient(ctx context.Context, db record.DB, id string) (Client, error) {
	if !plainID(id) {
		return Client{}, sql.ErrNoRows
	}
	c := Client{ID: id}
	var redirects, scopes, introspects string
	var created int64
	err := row(ctx, db, `SELECT id,name,redirect_uris,scopes,trusted,registered,document,confidential,machine,introspects,created_at FROM oauth.clients WHERE public_id=$1`, []any{id},
		&c.key, &c.Name, &redirects, &scopes, &c.Trusted, &c.Registered, &c.Document, &c.Confidential, &c.Machine, &introspects, &created)
	c.Redirects, c.Scopes, c.CreatedAt = strings.Fields(redirects), strings.Fields(scopes), time.Unix(created, 0)
	c.Introspects = strings.Fields(introspects)
	c.Trusted = c.Trusted && c.Confidential
	return c, err
}
