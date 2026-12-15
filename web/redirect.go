package web

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// LocalPath accepts a root-relative destination independently of Host or proxy
// headers. Check escapes too, but never reinterpret a decoded query as a path.
func LocalPath(target string) bool {
	if !strings.HasPrefix(target, "/") || strings.HasPrefix(target, "//") {
		return false
	}
	decoded, err := url.PathUnescape(target)
	if err != nil || !utf8.ValidString(decoded) || strings.Contains(target, `\`) || strings.IndexFunc(decoded, unicode.IsControl) >= 0 {
		return false
	}
	path, _, _ := strings.Cut(target, "?")
	path, _, _ = strings.Cut(path, "#")
	path, _ = url.PathUnescape(path)
	for segment := range strings.SplitSeq(path, "/") {
		if segment == "." || segment == ".." {
			return false
		}
	}
	return !strings.HasPrefix(path, "//") && !strings.Contains(path, `\`)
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
