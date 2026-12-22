package web

import (
	"mime"
	"net/http"
	"regexp"
	"strings"

	"github.com/mbriggs/grail/internal/deverror"
)

// formRefusal says why FormProtection refused a form. Only the development
// server shows it. Everyone else gets one message for every token failure.
type formRefusal struct {
	problem, help string // The help quotes code in backticks.
	foreign       bool   // Another origin sent it.
}

func (f *formRefusal) Error() string { return "web: " + f.problem }

var (
	noFormCookie = &formRefusal{
		problem: "The browser didn't send a valid form cookie",
		help:    "Grail sets the cookie when you open a page, and removes it when you sign in or out, even in another tab. Open the form again and submit the new copy. If that fails too, check that the browser accepts cookies from this address.",
	}
	noToken = &formRefusal{
		problem: "This form has no token",
		help:    "Render the form with `FormFor`, `Submission` or `ButtonTo`, which add the token. In a form you write by hand, add a hidden `authenticity_token` field with the value of `CSRFToken`. A script can send that value in the `X-CSRF-Token` header.",
	}
	wrongToken = &formRefusal{
		problem: "This form's token doesn't match the browser's session",
		help:    "The form is probably older than the session. Signing in or out does that, even in another tab. Open the form again and submit the new copy. If that fails too, look for a token that is cached or written into a template.",
	}
	lateToken = &formRefusal{
		problem: "No token at the start of this upload",
		help:    "Grail checks the token before it accepts a file. Put the hidden `authenticity_token` field before every file field and in the first 64 KiB of the form, or send the token in the `X-CSRF-Token` header.",
	}
)

var plainOrigin = regexp.MustCompile(`^https?://[\w.:\[\]-]{1,255}$`)

// tokenRefusal returns missing unless the form or its header has a token.
func tokenRefusal(r *http.Request, field string, missing *formRefusal) *formRefusal {
	if field != "" || r.Header.Get("X-CSRF-Token") != "" {
		return wrongToken
	}
	return missing
}

func otherOrigin(r *http.Request) *formRefusal {
	from := ""
	// The sender controls this text, so quote only an ordinary address.
	if origin := r.Header.Get("Origin"); plainOrigin.MatchString(origin) {
		from = " It came from " + origin + " and was sent to " + r.Host + "."
	}
	return &formRefusal{
		foreign: true,
		problem: "This form came from another address",
		help:    "Grail accepts a form only from a page with the same scheme, host and port." + from + " Two names for one machine, such as `localhost` and `127.0.0.1`, count as different hosts. Use a path such as `/products` as the form's action.",
	}
}

// explainRefusal tells the development server why a form was refused. The
// method is set only if the form's address is certainly wrong too. The routes
// always go along, because they name the private values in the address.
func (routes orderedRoutes) explainRefusal(w http.ResponseWriter, r *http.Request, why *formRefusal) {
	ctx := r.Context()
	if !deverror.Wanted(ctx) {
		return
	}
	r = r.WithContext(ctx) // Keep the caller's method.
	known := readFormMethod(r)
	d := routes.detail(r, "Form refused")
	d.Method, d.Message, d.Help = "", why.problem, why.help
	mux, misses := routes.match(r)
	allow, status := unmatched(r, misses)
	switch {
	case why.foreign: // Another site's form gets no route or suggestions.
	case mux != nil:
		if known {
			_, d.Route = mux.Handler(r)
		}
	case len(allow) != 0 && known, len(allow) == 0 && status == http.StatusNotFound:
		d.Method, d.Allow = r.Method, strings.Join(allow, ", ")
	}
	deverror.Attach(ctx, w, d)
}

// readFormMethod applies a form's _method field and reports whether the
// method is certain. It never reads a body that the refusal left unread.
func readFormMethod(r *http.Request) bool {
	if r.Method != http.MethodPost {
		return true
	}
	if r.PostForm != nil {
		return applyFormMethod(r)
	}
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return media != "application/x-www-form-urlencoded" && media != "multipart/form-data"
}
