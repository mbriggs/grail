package web

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type ApplicationHelper struct{}

// A question mark in an address must not start a mail header list.
func (ApplicationHelper) MailTo(address string) string {
	return "mailto:" + url.PathEscape(address)
}

// BackPath keeps the originating directory page or room when a profile
// opens. Direct visits and form redirects can have no usable referrer.
func (c *ApplicationController) BackPath() string {
	ref := c.Request.Referer()
	u, err := url.Parse(ref)
	if err != nil || !u.IsAbs() || u.Path == c.Request.URL.Path {
		return "/"
	}
	path := u.RequestURI()
	if c.AbsoluteURL(path) != ref {
		return "/"
	}
	return path
}

type ApplicationController struct {
	web.Controller
	web.ViewContent
	ApplicationHelper
	web.Paths
	DB          *sql.DB
	destination *web.EncryptedCookie[string]
	accounts.Viewer
	Assets    *web.Assets
	Alerts    *web.FlashStore[feedback]
	MailLinks accounts.MailLinks
	Limits    web.Counter
	FileLimit chat.AttachmentLimit
	Heading   string
	Scheme    string
	PushKey   string
	Version   string
	revision  string
	upgrade   *web.ViewSet
}

// Sign-in, verification, recovery and profile challenges use separate
// counters so exhausting one cannot lock someone out of another.
func (c *ApplicationController) allowAttempt(ctx context.Context, scope string) (bool, error) {
	limit := web.RateLimit{Scope: scope, Max: 10, Within: 3 * time.Minute}
	return limit.Allow(ctx, c.Limits, web.RemoteIP(c.Request))
}

func (c *ApplicationController) allowMail(ctx context.Context, scope, address string) (bool, error) {
	limit := web.RateLimit{Scope: scope + "/address", Max: 3, Within: 15 * time.Minute}
	return limit.Allow(ctx, c.Limits, address)
}

//go:embed templates/*/*.html.grail
var files embed.FS

func loadViews(entries ...web.ViewBinding) *web.ViewSet {
	return web.MustLoadApplicationViews(files, entries...)
}

const sessionCookie web.SessionCookie = "session_token"

// A domain permission check can fail even after a controller filter passes.
// Preserve other failures, including a failed rollback alongside a denial.
func permissionResult(response web.Response, err error) (web.Response, error) {
	if report.IsOnly(err, accounts.ErrForbidden) {
		return web.Head(http.StatusForbidden), nil
	}
	if err != nil {
		return nil, err
	}
	return response, nil
}

func (c *ApplicationController) streamError(entry web.View[ApplicationHelper, string], message string, status int) web.Response {
	return func(w http.ResponseWriter) error {
		w.Header().Set("Content-Type", web.TurboStream+"; charset=utf-8")
		w.WriteHeader(status)
		return entry.Execute(w, c.ViewSnapshot(), c.ApplicationHelper, message)
	}
}

type feedback struct{ Alert, Notice string }

func (c *ApplicationController) feedback() feedback {
	messages, _ := c.Alerts.TakeFor(c, c.Request, c.Request.URL.EscapedPath())
	return messages
}

func (c *ApplicationController) redirectAlert(target, message string) (web.Response, error) {
	return web.RedirectTo(target, 302), c.Alerts.PutFor(c, c.Request, target, feedback{Alert: message})
}

func (c *ApplicationController) redirectNotice(target, message string) (web.Response, error) {
	return web.RedirectTo(target, 302), c.Alerts.PutFor(c, c.Request, target, feedback{Notice: message})
}

func (c *ApplicationController) alert(context.Context) (string, error) {
	return c.feedback().Alert, nil
}

// All controllers inheriting ApplicationController require sign-in.
// Exempt public actions in their controller filters.
func (*ApplicationController) Filters() web.Filters[*ApplicationController] {
	return web.Filters[*ApplicationController]{
		{Before: (*ApplicationController).preparePage},
		{Before: (*ApplicationController).checkAddress},
		{Name: "session", Before: (*ApplicationController).requireAuthentication},
		{Before: (*ApplicationController).checkBrowser},
	}
}

func (c *ApplicationController) ThemeMedia(color string) string {
	if c.Scheme == "" {
		return "(prefers-color-scheme: " + color + ")"
	}
	if c.Scheme == color {
		return "all"
	}
	return "not all"
}

func (c *ApplicationController) preparePage(context.Context) (web.Response, error) {
	if cookie, err := c.Request.Cookie("color_scheme"); err == nil && (cookie.Value == "light" || cookie.Value == "dark") {
		c.Scheme = cookie.Value
	}
	c.Header().Set("X-Version", c.Version)
	if c.revision != "" {
		c.Header().Set("X-Rev", c.revision)
	}
	return nil, nil
}

func (c *ApplicationController) checkAddress(ctx context.Context) (web.Response, error) {
	r := c.Request
	ctx = accounts.WithDevice(ctx, web.RemoteIP(r), r.UserAgent())
	c.Request = r.WithContext(ctx)
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return nil, nil
	}
	blocked, err := accounts.AddressBlocked(ctx, c.DB)
	if err != nil {
		return nil, err
	}
	if blocked {
		return web.Head(http.StatusTooManyRequests), nil
	}
	return nil, nil
}

func (c *ApplicationController) requireAuthentication(ctx context.Context) (web.Response, error) {
	r := c.Request
	// Bot credentials must never become part of a browser return URL.
	if c.Query.Has("bot_key") {
		return web.Head(http.StatusForbidden), nil
	}
	viewer, err := accounts.CurrentViewer(ctx, c.DB, sessionCookie.Token(r))
	if report.IsOnly(err, accounts.ErrUnauthorized) {
		return c.RedirectToLogin("/session/new", "/"), c.rememberDestination()
	}
	if err != nil {
		return nil, err
	}
	c.Viewer = viewer
	return nil, nil
}

// PushSession lets a browser recognize session rotation without exposing
// the cookie or the digest used to look up the session in the database.
func (c *ApplicationController) PushSession() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte("push-session:"+sessionCookie.Token(c.Request))))
}

// Sign-in links can arrive by email or QR code. Keep the destination
// in the requesting browser so it never travels with the link.
func (c *ApplicationController) rememberDestination() error {
	r := c.Request
	dest := r.Header.Get("Sec-Fetch-Dest")
	if r.Method != http.MethodGet || (dest != "" && dest != "document") || r.Header.Get("Turbo-Frame") != "" {
		return nil
	}
	path := r.URL.RequestURI()
	if path != "/" && web.LocalPath(path) {
		err := c.destination.Set(c, r, path, time.Now().Add(15*time.Minute))
		if err != web.ErrCookieOverflow {
			return err
		}
	}
	// A home visit or oversized URL supersedes any previous destination.
	c.destination.Take(c, r)
	return nil
}

// An explicit form destination wins over later requests from other tabs.
func (c *ApplicationController) transition(token, target string) (web.Response, error) {
	saved, _ := c.destination.Take(c, c.Request)
	return web.RedirectTo(cmp.Or(target, saved, "/"), 302), sessionCookie.Set(c, c.Request, token)
}

func (c *ApplicationController) requireAdmin(context.Context) (web.Response, error) {
	if !c.Administrator {
		return web.Head(403), nil
	}
	c.Header().Set("Referrer-Policy", "no-referrer")
	return nil, nil
}
