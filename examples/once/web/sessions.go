package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"time"

	"database/sql"
	"github.com/mbriggs/grail/cache"
	domain "github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

const sessionCookie = "session_token"

type Sessions struct {
	ApplicationController
	Limits       web.Counter
	ResetEnabled bool
}

func authenticationActions(db *sql.DB) (web.Actions, *web.Actions, error) {
	c := Sessions{ApplicationController: ApplicationController{DB: db}, Limits: cache.NewMemoryCounters(1 << 20)}
	c.Heading = "Account"
	c.Paths = web.Paths("/session")
	var resets *web.Actions
	if key := os.Getenv("RESET_KEY"); key != "" {
		passwords, err := domain.NewPasswords(key)
		if err != nil {
			return web.Actions{}, nil, errors.New("set RESET_KEY to a hex-encoded 32-byte key")
		}
		c.ResetEnabled = true
		resets = PasswordResets{ApplicationController: ApplicationController{DB: db}, Links: passwords, Limits: c.Limits}.actions()
	}
	login := web.Page("session/new", (*Sessions).New)
	account := web.Page("session/show", (*Sessions).Show)
	c.Views = loadViews(login, account)
	return web.BindActions(c, web.Methods[*Sessions]{
		New:     login.Run,
		Create:  (*Sessions).Create,
		Destroy: (*Sessions).Destroy,
		Show:    account.Run,
	}, htmlOnly), resets, nil
}

// All controllers inheriting ApplicationController require sign-in.
// Exempt individual public actions on their controller, as below.
func (*ApplicationController) Filters() web.Filters[*ApplicationController] {
	return web.Filters[*ApplicationController]{{Name: "session", Before: (*ApplicationController).requireAuthentication}}
}

func (c *ApplicationController) requireAuthentication(ctx context.Context) (web.Response, error) {
	r := c.Request
	id, err := domain.Resume(ctx, c.DB, sessionToken(r))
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
	c.UserID = id
	return nil, nil
}

func (*Sessions) Filters() web.Filters[*Sessions] {
	return web.Filters[*Sessions]{{Skip: "session", Only: []string{"New", "Create"}}, {Before: (*Sessions).ensureUser, Only: []string{"New"}}}
}

func (c *Sessions) ensureUser(ctx context.Context) (web.Response, error) {
	exists, err := domain.Users.Exists(ctx, c.DB)
	if !exists && err == nil {
		return c.Redirect("/first_run"), nil
	}
	return nil, err
}

func sessionToken(r *http.Request) string {
	cookie, err := r.Cookie(web.HostCookieName(r, sessionCookie))
	if err != nil {
		return ""
	}
	return cookie.Value
}

func transition(r *http.Request, token, target string) web.Response {
	return transitionStatus(r, token, target, 0)
}
func transitionStatus(r *http.Request, token, target string, status int) web.Response {
	return func(w http.ResponseWriter) error {
		cookie := &http.Cookie{Name: web.HostCookieName(r, sessionCookie), Value: token, Path: "/", HttpOnly: true, Secure: web.IsHTTPS(r), SameSite: http.SameSiteLaxMode}
		if token == "" {
			cookie.MaxAge = -1
		}
		http.SetCookie(w, cookie)
		web.ResetCSRF(w, r)
		return web.Redirect(w, r, target, status)
	}
}

type loginForm struct{ ReturnTo, Error string }

func (c *Sessions) New(context.Context) (loginForm, error) {
	target := c.Request.URL.Query().Get("return_to")
	if !web.LocalPath(target) {
		target = "/session"
	}
	return loginForm{ReturnTo: target}, nil
}

func (c *Sessions) Show(ctx context.Context) (string, error) {
	user, err := domain.Users.Find(ctx, c.DB, c.UserID)
	return user.EmailAddress, err
}

func (c *Sessions) Create(ctx context.Context) (web.Response, error) {
	r := c.Request
	limit := web.RateLimit{Scope: "session", Max: 10, Within: 3 * time.Minute}
	allowed, err := limit.Allow(ctx, c.Limits, web.RemoteIP(r))
	if err != nil {
		return nil, err
	}
	if !allowed {
		return web.Render(c, "session/new", loginForm{Error: "Try again later."}, http.StatusTooManyRequests), nil
	}
	email, emailErr := params.Scalar[string](r.PostForm["email_address"])
	password, passwordErr := params.Scalar[string](r.PostForm["password"])
	target, _ := params.Scalar[string](r.PostForm["return_to"])
	if !web.LocalPath(target) {
		target = "/session"
	}
	form := loginForm{ReturnTo: target, Error: "Check your email address and password."}
	if emailErr != nil || passwordErr != nil || r.MultipartForm != nil && len(r.MultipartForm.File) > 0 {
		return web.Render(c, "session/new", form, http.StatusBadRequest), nil
	}
	token, err := domain.SignIn(ctx, c.DB, email, password, sessionToken(r))
	if report.Single(err) && errors.Is(err, domain.ErrUnauthorized) {
		return web.Render(c, "session/new", form, http.StatusUnauthorized), nil
	}
	if err != nil {
		return nil, err
	}
	return transition(c.Request, token, target), nil
}

func (c *Sessions) Destroy(ctx context.Context) (web.Response, error) {
	if err := domain.SignOut(ctx, c.DB, sessionToken(c.Request)); err != nil {
		return nil, err
	}
	return transition(c.Request, "", "/session/new"), nil
}
