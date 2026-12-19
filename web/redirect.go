package web

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/mbriggs/grail/internal/localpath"
)

// LocalPath accepts a root-relative destination independently of Host or proxy
// headers. Check escapes too, but never reinterpret a decoded query as a path.
func LocalPath(target string) bool { return localpath.Valid(target) }

// AbsoluteURL expands a local route against the request host and effective
// scheme. It returns "" for an invalid destination or missing authority.
// Validate Host at the application boundary. Use a configured origin for
// links sent outside the request, such as password reset emails.
func (c *Controller) AbsoluteURL(target string) string {
	r := c.Request
	if r == nil || !LocalPath(target) {
		return ""
	}
	base, err := url.Parse("http://" + r.Host)
	if err != nil || base.Hostname() == "" || base.Host != r.Host {
		return ""
	}
	u, err := url.Parse(target)
	if err != nil {
		return ""
	}
	u.Scheme, u.Host = "http", r.Host
	if IsHTTPS(r) {
		u.Scheme = "https"
	}
	return u.String()
}

// RedirectToLogin sends a guest to a local sign-in path without a query
// or fragment. For GET requests it carries the current local path and
// query in return_to unless they match the default destination. Use
// Redirect instead for requests containing secrets.
func (c *Controller) RedirectToLogin(login, fallback string) Response {
	if strings.ContainsAny(login, "?#") {
		return func(http.ResponseWriter) error {
			return errors.New("web: expected login path without query or fragment")
		}
	}
	if r := c.Request; r != nil && r.Method == http.MethodGet {
		if path := r.URL.RequestURI(); path != fallback && LocalPath(path) {
			login += "?return_to=" + url.QueryEscape(path)
		}
	}
	return c.Redirect(login)
}

// ReturnTo reads one local return_to path from the query on GET and HEAD
// or the parsed form body on submission. Missing, ambiguous and unsafe
// paths use fallback. An invalid fallback defaults to the site root.
func (c *Controller) ReturnTo(fallback string) string {
	target, _ := c.returnPath(fallback)
	return target
}

func (c *Controller) returnPath(fallback string) (string, bool) {
	r := c.Request
	var target string
	var supplied bool
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		query, err := url.ParseQuery(r.URL.RawQuery)
		supplied = query.Has("return_to")
		if err == nil && len(query["return_to"]) == 1 {
			target = query.Get("return_to")
		}
	default:
		supplied = r.PostForm.Has("return_to")
		target, _ = ParamText(r, "return_to")
	}
	if !LocalPath(target) {
		target = localFallback(fallback)
	}
	return target, supplied
}

// BackPath returns the previous local path and query for a Back link.
// Missing, ambiguous, cross-origin and same-page referrers use fallback.
// An invalid fallback defaults to the site root.
func (c *Controller) BackPath(fallback string) string {
	r := c.Request
	if r == nil || len(r.Header.Values("Referer")) != 1 {
		return localFallback(fallback)
	}
	ref := r.Referer()
	u, err := url.Parse(ref)
	if err != nil || !u.IsAbs() || u.Path == r.URL.Path {
		return localFallback(fallback)
	}
	path := u.RequestURI()
	if c.AbsoluteURL(path) != ref {
		return localFallback(fallback)
	}
	return path
}

func localFallback(fallback string) string {
	if LocalPath(fallback) {
		return fallback
	}
	return "/"
}

// Redirect returns a local redirect with the default status for this request.
func (c *Controller) Redirect(target string) Response {
	return func(w http.ResponseWriter) error { return Redirect(w, c.Request, target, 0) }
}

// RedirectTo stages a local redirect with an explicit 301, 302, 303,
// 307 or 308 status. Use Controller.Redirect for method-based defaults.
func RedirectTo(target string, status int) Response {
	return func(w http.ResponseWriter) error { return Redirect(w, nil, target, status) }
}

// Redirect writes a local redirect. Status zero selects 302 for GET and HEAD
// and 303 for other methods. An application may explicitly request
// another redirect status. External links require a separate caller policy.
func Redirect(w http.ResponseWriter, r *http.Request, target string, status int) error {
	status, err := redirectStatus(r, target, status)
	if err != nil {
		return err
	}
	writeRedirect(w, target, status)
	return nil
}

func redirectStatus(r *http.Request, target string, status int) (int, error) {
	if status == 0 {
		if r == nil {
			return 0, errors.New("web: default redirect status requires a request")
		}
		status = http.StatusSeeOther
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			status = http.StatusFound
		}
	}
	if !LocalPath(target) {
		return 0, errors.New("web: invalid local redirect")
	}
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
	default:
		return 0, errors.New("web: invalid redirect status")
	}
	return status, nil
}

func writeRedirect(w http.ResponseWriter, target string, status int) {
	// http.Redirect cleans fragment segments as if they belonged to the
	// path. Preserve the validated path, query and fragment exactly.
	w.Header().Set("Location", target)
	w.WriteHeader(status)
}
