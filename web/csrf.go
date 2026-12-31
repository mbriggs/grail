package web

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"time"

	"github.com/mbriggs/grail/internal/failurehook"
)

type csrfKey struct{}

const tokenCookie = "grail_csrf" // #nosec G101 -- Cookie name only. Each secret is random.

// FormProtection protects browser routes. SessionCookie names an opaque,
// per-session cookie before hostCookieName applies its HTTPS prefix.
type FormProtection struct {
	// StreamLimits overrides MaxBytes for application/octet-stream requests
	// matching a method and path, e.g. "POST /imports". Each limit must be positive.
	StreamLimits  map[string]int64
	SessionCookie SessionCookie
	// MaxUploads limits concurrent multipart parsing and handlers.
	// Zero defaults to eight concurrent requests.
	MaxUploads int
	// MaxUploadsPerIP is how many of those one RemoteNetwork can have, so that nobody
	// takes them all. Zero gives it half, rounded up. Set it to MaxUploads if most people
	// share an address, as in an office. Without TrustProxies, everyone behind a proxy
	// shares the proxy's.
	MaxUploadsPerIP int
	MaxBytes        int64
	// MaxMultipartBytes overrides MaxBytes for multipart forms, including framing.
	MaxMultipartBytes int64
	// UploadTime replaces the server's read timeout for a multipart form with a valid
	// token, and the response gets as long as usual afterwards. A sender that is silent
	// for 30 seconds is still cut off. Anyone can get a token from a page with a form, so
	// strangers have this long too. Zero keeps the server's timeouts.
	UploadTime time.Duration
}

func csrfCookie(r *http.Request, value string, age int) *http.Cookie {
	// Keep the secret on top-level links from other sites. Replacing it
	// during that GET would invalidate forms still open in other tabs.
	// #nosec G124 -- hostCookie applies the same attributes as the session cookie.
	cookie := hostCookie(r, tokenCookie)
	cookie.Value, cookie.MaxAge = value, age
	return cookie
}

// resetCSRF discards the browser secret on session transitions. Redirect
// to a fresh GET before submitting the next form.
func resetCSRF(w HeaderWriter, r *http.Request) {
	w.Header().Add("Set-Cookie", csrfCookie(r, "", -1).String())
}

func (p FormProtection) authenticator(r *http.Request, secret []byte) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("grail.csrf.v1\x00"))
	mac.Write([]byte(p.SessionCookie.Token(r)))
	return mac.Sum(nil)
}

// The browser sees a fresh mask on every response. Earlier forms stay
// usable until the browser secret or session changes.
func mask(token []byte) string {
	var buf [2 * sha256.Size]byte
	rand.Read(buf[:sha256.Size])
	subtle.XORBytes(buf[sha256.Size:], buf[:sha256.Size], token)
	return base64.RawURLEncoding.EncodeToString(buf[:])
}

func matches(token []byte, encoded string) bool {
	if len(encoded) != base64.RawURLEncoding.EncodedLen(2*sha256.Size) {
		return false
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || len(data) != 2*sha256.Size {
		return false
	}
	for i := range token {
		data[i] ^= data[i+sha256.Size]
	}
	return hmac.Equal(data[:sha256.Size], token)
}

var errFormConfiguration = errors.New("web: invalid form protection configuration")

// Check validates byte budgets and mux patterns during application startup.
func (p FormProtection) Check() (err error) {
	if p.SessionCookie != "" && !p.SessionCookie.valid() || p.MaxBytes < 0 || p.MaxMultipartBytes < 0 || p.MaxUploads < 0 || p.MaxUploadsPerIP < 0 || p.UploadTime < 0 {
		return errFormConfiguration
	}
	// ServeMux.Handle reports invalid and conflicting patterns by panic.
	defer func() {
		if recover() != nil {
			err = errFormConfiguration
		}
	}()
	streamPatterns(p.StreamLimits)
	return nil
}

func (p FormProtection) Handler(next http.Handler) http.Handler { return p.handler(next, nil) }

// handler calls explain, if set, before it refuses a form. The development
// server uses it to say why. The response itself stays the same.
func (p FormProtection) handler(next http.Handler, explain func(http.ResponseWriter, *http.Request, *formRefusal)) http.Handler {
	if p.SessionCookie != "" && !p.SessionCookie.valid() {
		panic("web: invalid or reserved session cookie name")
	}
	if p.MaxBytes < 0 || p.MaxMultipartBytes < 0 {
		panic("web: negative form byte limit")
	}
	if p.MaxUploads < 0 || p.MaxUploadsPerIP < 0 || p.UploadTime < 0 {
		panic("web: negative MaxUploads, MaxUploadsPerIP or UploadTime")
	}
	if p.MaxUploads == 0 {
		p.MaxUploads = 8
	}
	uploads := NewUploadLimit(p.MaxUploads)
	if p.MaxBytes == 0 {
		p.MaxBytes = 64 << 10
	}
	streams := streamPatterns(p.StreamLimits)
	reject := func(w http.ResponseWriter, r *http.Request, why *formRefusal) {
		failurehook.Notify(r.Context(), why)
		if explain != nil {
			explain(w, r, why)
		}
		http.Error(w, "Reload the form and try again.", http.StatusForbidden)
	}
	origins := http.NewCrossOriginProtection()
	origins.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		why := otherOrigin(r)
		failurehook.Notify(r.Context(), why)
		if explain != nil {
			explain(w, r, why)
		}
		http.Error(w, origins.Check(r).Error(), http.StatusForbidden)
	}))
	return origins.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		safe := r.Method == http.MethodGet || r.Method == http.MethodHead
		secret := csrfSecret(r)
		if len(secret) != sha256.Size {
			if !safe {
				reject(w, r, noFormCookie)
				return
			}
			secret = make([]byte, sha256.Size)
			rand.Read(secret)
			http.SetCookie(w, csrfCookie(r, base64.RawURLEncoding.EncodeToString(secret), 0))
		}
		token := p.authenticator(r, secret)
		if safe {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), csrfKey{}, mask(token))))
			return
		}
		multipartLimit, err := p.prepareBrowserForm(w, r, streams, token)
		if multipartLimit > 0 {
			release, busy := p.admit(uploads, r)
			if busy != nil {
				busy.respond(w)
				return
			}
			defer release()
			err = p.parseUpload(w, r, multipartLimit)
		}
		if r.MultipartForm != nil {
			defer removeUploads(r, r.MultipartForm)
		}
		if why, refused := errors.AsType[*formRefusal](err); refused {
			reject(w, r, why)
			return
		}
		if err != nil {
			formParseError(w, r, err)
			return
		}
		if !matches(token, r.PostForm.Get("authenticity_token")) && !matches(token, r.Header.Get("X-CSRF-Token")) {
			reject(w, r, tokenRefusal(r, r.PostForm.Get("authenticity_token"), noToken))
			return
		}
		if r.Method == http.MethodPost && !applyFormMethod(r) {
			http.Error(w, "Invalid method.", http.StatusBadRequest)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), csrfKey{}, mask(token))))
	}))
}

func formParseError(w http.ResponseWriter, r *http.Request, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		http.Error(w, "Form too large.", http.StatusRequestEntityTooLarge)
		return
	}
	if stored := storageFailure(err); stored != nil {
		Failure(w, r, stored)
		return
	}
	http.Error(w, "Invalid form.", http.StatusBadRequest)
}

func applyFormMethod(r *http.Request) bool {
	if len(r.PostForm["_method"]) > 1 || r.MultipartForm != nil && len(r.MultipartForm.File["_method"]) != 0 {
		return false
	}
	switch method := strings.ToUpper(r.PostForm.Get("_method")); method {
	case "PATCH", "PUT", "DELETE":
		r.Method = method
	case "":
	default:
		return false
	}
	return true
}

func csrfSecret(r *http.Request) []byte {
	c, err := r.Cookie(hostCookieName(r, tokenCookie))
	if err != nil || len(c.Value) != base64.RawURLEncoding.EncodedLen(sha256.Size) {
		return nil
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(c.Value)
	if err != nil {
		return nil
	}
	return decoded
}

// ServeMux may return a redirect with the same pattern as a registered
// route. Only the registered handler carries the stream budget.
type streamLimit struct {
	http.Handler
	bytes int64
}

func streamPatterns(limits map[string]int64) *http.ServeMux {
	if len(limits) == 0 {
		return nil
	}
	mux := http.NewServeMux()
	for pattern, limit := range limits {
		method, _, _ := strings.Cut(pattern, " ")
		switch method {
		case "POST", "PUT", "PATCH", "DELETE":
		default:
			panic("web: stream limit requires an explicit write method")
		}
		if limit <= 0 {
			panic("web: nonpositive stream limit")
		}
		mux.Handle(pattern, streamLimit{http.NotFoundHandler(), limit})
	}
	return mux
}

// prepareBrowserForm parses ordinary forms. Multipart forms return their
// byte limit after early token validation, before reserving an upload slot.
func (p FormProtection) prepareBrowserForm(w http.ResponseWriter, r *http.Request, streams *http.ServeMux, token []byte) (int64, error) {
	media, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	limit := p.browserLimit(r, streams, err == nil && media == "multipart/form-data")
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if r.ContentLength > limit {
		return 0, &http.MaxBytesError{Limit: limit}
	}
	if err != nil && r.Header.Get("Content-Type") != "" {
		return 0, err
	}
	switch media {
	case "multipart/form-data":
		if !matches(token, r.Header.Get("X-CSRF-Token")) {
			if err := checkMultipartToken(r, params["boundary"], token); err != nil {
				return 0, err
			}
		}
		return limit, nil
	case "application/x-www-form-urlencoded":
		// net/http reads urlencoded bodies only on POST, PUT and PATCH.
		if r.Method == http.MethodDelete {
			copy := r.WithContext(r.Context())
			copy.Method = http.MethodPost
			err := copy.ParseForm()
			r.PostForm, r.Form = copy.PostForm, copy.Form
			return 0, err
		}
	}
	return 0, r.ParseForm()
}

// Token returns the masked token for an HTML field or X-CSRF-Token header.
// A standalone render without a request has no token.
func Token(r *http.Request) string {
	if r == nil {
		return ""
	}
	token, _ := r.Context().Value(csrfKey{}).(string)
	return token
}

// Authenticate a bounded prefix before ParseMultipartForm can spool a file.
// Replay every byte read, including the multipart reader's lookahead.
func checkMultipartToken(r *http.Request, boundary string, token []byte) error {
	if boundary == "" {
		return http.ErrMissingBoundary
	}
	var prefix bytes.Buffer
	input := io.LimitReader(r.Body, 64<<10)
	reader := multipart.NewReader(io.TeeReader(input, &prefix), boundary)
	for {
		part, err := reader.NextPart()
		if prefix.Len() == 64<<10 && err != nil {
			return tokenRefusal(r, "", lateToken) // The limit can look like the end of the form.
		}
		if errors.Is(err, io.EOF) {
			return tokenRefusal(r, "", noToken)
		}
		if err != nil {
			return err
		}
		if part.FileName() != "" {
			return tokenRefusal(r, "", lateToken)
		}
		if part.FormName() != "authenticity_token" {
			continue
		}
		value, err := io.ReadAll(io.LimitReader(part, 128))
		if err != nil {
			return err
		}
		if !matches(token, string(value)) {
			return tokenRefusal(r, string(value), noToken)
		}
		r.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(&prefix, r.Body), r.Body}
		return nil
	}
}

func (p FormProtection) parseUpload(w http.ResponseWriter, r *http.Request, limit int64) error {
	defer waitFor(w, r, p.UploadTime)()
	return parseMultipart(r, limit)
}

// admit takes a place for a multipart form, unless its sender's network has its share.
// The token before it only proves that the sender read a page, so this is all that keeps
// a stranger from taking every place.
func (p FormProtection) admit(uploads *UploadLimit, r *http.Request) (release func(), busy *ThrottleError) {
	share := cmp.Or(p.MaxUploadsPerIP, (p.MaxUploads+1)/2)
	if RemoteNetwork(r) == "" {
		share = 0 // Nothing tells the visitors behind a socket apart.
	}
	release, err := uploads.enter(r, share)
	return release, throttled(err)
}

func (p FormProtection) browserLimit(r *http.Request, streams *http.ServeMux, multipart bool) int64 {
	limit := p.MaxBytes
	if multipart && p.MaxMultipartBytes != 0 {
		limit = p.MaxMultipartBytes
	} else if streams != nil && r.Header.Get("Content-Type") == "application/octet-stream" {
		handler, _ := streams.Handler(r)
		if stream, ok := handler.(streamLimit); ok {
			limit = stream.bytes
		}
	}
	return limit
}
