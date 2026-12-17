package web

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type ApplicationHelper struct{}

type ApplicationController struct {
	web.Controller
	ApplicationHelper
	web.Paths
	DB *sql.DB
	domain.Viewer
	Alerts    *web.FlashStore[string]
	Invites   domain.InvitationsByMail
	Limits    web.Counter
	FileLimit domain.AttachmentLimit
	Heading   string
	PushKey   string
}

//go:embed templates/*/*.html.grail
var files embed.FS

func loadViews(entries ...web.ViewBinding) *web.ViewSet {
	return web.MustLoadApplicationViews(files, entries...)
}

func status(code int) web.Response {
	return func(w http.ResponseWriter) error { w.WriteHeader(code); return nil }
}

const sessionCookie = "session_token"

func (c *ApplicationController) found(target string) web.Response {
	return func(w http.ResponseWriter) error { return web.Redirect(w, c.Request, target, http.StatusFound) }
}

func (c *ApplicationController) redirectAlert(target, message string) (web.Response, error) {
	flash := c.Alerts.Load(c.Request)
	flash.Set("alert", message)
	return c.found(target), c.Alerts.Commit(c, c.Request, flash)
}

func (c *ApplicationController) alert(context.Context) (string, error) {
	flash := c.Alerts.Load(c.Request)
	message, _ := flash.Get("alert")
	return message, c.Alerts.Commit(c, c.Request, flash)
}

// All controllers inheriting ApplicationController require sign-in.
// Exempt public actions in their controller filters.
func (*ApplicationController) Filters() web.Filters[*ApplicationController] {
	return web.Filters[*ApplicationController]{
		{Before: (*ApplicationController).checkAddress},
		{Name: "session", Before: (*ApplicationController).requireAuthentication},
	}
}

func (c *ApplicationController) checkAddress(ctx context.Context) (web.Response, error) {
	r := c.Request
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return nil, nil
	}
	ctx, blocked, err := domain.CheckAddress(ctx, c.DB, web.RemoteIP(r))
	if err != nil {
		return nil, err
	}
	if blocked {
		return status(http.StatusTooManyRequests), nil
	}
	c.Request = r.WithContext(ctx)
	return nil, nil
}

func (c *ApplicationController) requireAuthentication(ctx context.Context) (web.Response, error) {
	r := c.Request
	viewer, err := domain.CurrentViewer(ctx, c.DB, sessionToken(r))
	if report.Single(err) && errors.Is(err, domain.ErrUnauthorized) {
		login := "/session/new"
		if path := r.URL.RequestURI(); r.Method == http.MethodGet && path != "/" && path != "/session" && web.LocalPath(path) {
			login += "?return_to=" + url.QueryEscape(path)
		}
		return c.Redirect(login), nil
	}
	if err != nil {
		return nil, err
	}
	c.Viewer = viewer
	return nil, nil
}

func (c *ApplicationController) ensureUser(ctx context.Context) (web.Response, error) {
	exists, err := domain.Users.Exists(ctx, c.DB)
	if !exists && err == nil {
		return c.Redirect("/first_run"), nil
	}
	return nil, err
}

// PushSession lets a browser recognize session rotation without exposing
// the cookie or the digest used to look up the session in the database.
func (c *ApplicationController) PushSession() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte("push-session:"+sessionToken(c.Request))))
}

func sessionToken(r *http.Request) string {
	cookie, err := r.Cookie(web.HostCookieName(r, sessionCookie))
	if err != nil {
		return ""
	}
	return cookie.Value
}

func (c *ApplicationController) transition(token, target string) web.Response {
	r := c.Request
	cookie := &http.Cookie{Name: web.HostCookieName(r, sessionCookie), Value: token, Path: "/", HttpOnly: true, Secure: web.IsHTTPS(r), SameSite: http.SameSiteLaxMode}
	if token == "" {
		cookie.MaxAge = -1
	}
	c.Header().Add("Set-Cookie", cookie.String())
	web.ResetCSRF(c, r)
	return c.found(target)
}

func (c *ApplicationController) requireAdmin(context.Context) (web.Response, error) {
	if !c.Administrator {
		return status(403), nil
	}
	c.Header().Set("Referrer-Policy", "no-referrer")
	return nil, nil
}

func (c *ApplicationController) guestStyles(ctx context.Context) (web.Response, error) {
	version, err := domain.StylesVersion(ctx, c.DB)
	c.StylesVersion = version
	return nil, err
}
