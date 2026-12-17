package web

import (
	"errors"
	"net/http"
	"net/url"

	"github.com/mbriggs/grail/internal/localpath"
)

// LocalPath accepts a root-relative destination independently of Host or proxy
// headers. Check escapes too, but never reinterpret a decoded query as a path.
func LocalPath(target string) bool { return localpath.Valid(target) }

// ReturnTo reads one local return_to path from the query on GET and HEAD
// or the parsed form body on submission. Missing, ambiguous and unsafe
// paths use fallback. An invalid fallback defaults to the site root.
func (c *Controller) ReturnTo(fallback string) string {
	r := c.Request
	var target string
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if query, err := url.ParseQuery(r.URL.RawQuery); err == nil && len(query["return_to"]) == 1 {
			target = query.Get("return_to")
		}
	default:
		target, _ = FormText(r, "return_to")
	}
	if LocalPath(target) {
		return target
	}
	if LocalPath(fallback) {
		return fallback
	}
	return "/"
}

// Redirect returns a local redirect with the default status for this request.
func (c *Controller) Redirect(target string) Response {
	return func(w http.ResponseWriter) error { return Redirect(w, c.Request, target, 0) }
}

// Redirect writes a local redirect. Status zero selects 302 for GET and HEAD
// and 303 for other methods. An application may explicitly request
// another redirect status. External links require a separate caller policy.
func Redirect(w http.ResponseWriter, r *http.Request, target string, status int) error {
	if !LocalPath(target) {
		return errors.New("web: invalid local redirect")
	}
	switch status {
	case 0:
		status = http.StatusSeeOther
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			status = http.StatusFound
		}
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
	default:
		return errors.New("web: invalid redirect status")
	}
	// http.Redirect cleans fragment segments as if they belonged to the
	// path. Preserve the validated path, query and fragment exactly.
	w.Header().Set("Location", target)
	w.WriteHeader(status)
	return nil
}
