package web

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"mime"
	"net/http"
)

type csrfKey struct{}

const tokenCookie = "grail_csrf"

// FormProtection protects browser routes. SessionCookie names an opaque,
// per-session cookie before HostCookieName applies its HTTPS prefix.
type FormProtection struct {
	// MaxUploads limits concurrent handlers with uploaded files after form
	// parsing and authentication of the CSRF token. Zero leaves it unlimited.
	MaxUploads int
	MaxBytes   int64
	// MaxMultipartBytes overrides MaxBytes for multipart forms, including framing.
	MaxMultipartBytes int64
	SessionCookie     string
}

func Forms(next http.Handler) http.Handler { return FormProtection{}.Handler(next) }
func FormsWithLimit(next http.Handler, maxBytes int64) http.Handler {
	return FormProtection{MaxBytes: maxBytes}.Handler(next)
}

func csrfCookie(r *http.Request, value string, age int) *http.Cookie {
	// Keep the secret on top-level links from other sites. Replacing it
	// during that GET would invalidate forms still open in other tabs.
	return &http.Cookie{Name: HostCookieName(r, tokenCookie), Value: value, MaxAge: age, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: IsHTTPS(r)}
}

// ResetCSRF discards the browser secret on session transitions. Redirect
// to a fresh GET before submitting the next form.
func ResetCSRF(w HeaderWriter, r *http.Request) {
	w.Header().Add("Set-Cookie", csrfCookie(r, "", -1).String())
}

func (p FormProtection) authenticator(r *http.Request, secret []byte) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("grail.csrf.v1\x00"))
	if p.SessionCookie != "" {
		if session, err := r.Cookie(HostCookieName(r, p.SessionCookie)); err == nil {
			mac.Write([]byte(session.Value))
		}
	}
	return mac.Sum(nil)
}

// The browser sees a fresh mask on every response. Earlier forms stay
// usable until the browser secret or session changes.
func mask(token []byte) string {
	var buf [2 * sha256.Size]byte
	rand.Read(buf[:sha256.Size])
	for i, b := range token {
		buf[i+sha256.Size] = buf[i] ^ b
	}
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

func (p FormProtection) Handler(next http.Handler) http.Handler {
	if p.MaxUploads < 0 {
		panic("web: negative MaxUploads")
	}
	if p.MaxUploads > 0 {
		next = NewUploadLimit(p.MaxUploads).Handler(next)
	}
	if p.MaxBytes == 0 {
		p.MaxBytes = 64 << 10
	}
	return http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		safe := r.Method == http.MethodGet || r.Method == http.MethodHead
		secret := csrfSecret(r)
		if len(secret) != sha256.Size {
			if !safe {
				rejectToken(w)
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
		err := p.parseBrowserForm(w, r)
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				http.Error(w, "Form too large.", 413)
				return
			}
			http.Error(w, "Invalid form.", 400)
			return
		}
		if !matches(token, r.PostForm.Get("authenticity_token")) && !matches(token, r.Header.Get("X-CSRF-Token")) {
			rejectToken(w)
			return
		}
		if r.Method == http.MethodPost {
			if len(r.PostForm["_method"]) > 1 || r.MultipartForm != nil && len(r.MultipartForm.File["_method"]) != 0 {
				http.Error(w, "Invalid method.", http.StatusBadRequest)
				return
			}
			switch method := r.PostForm.Get("_method"); method {
			case "PATCH", "PUT", "DELETE":
				r.Method = method
			case "":
			default:
				http.Error(w, "Invalid method.", 400)
				return
			}
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), csrfKey{}, mask(token))))
	}))
}

func csrfSecret(r *http.Request) []byte {
	c, err := r.Cookie(HostCookieName(r, tokenCookie))
	if err != nil || len(c.Value) != base64.RawURLEncoding.EncodedLen(sha256.Size) {
		return nil
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(c.Value)
	if err != nil {
		return nil
	}
	return decoded
}

func rejectToken(w http.ResponseWriter) { http.Error(w, "Reload the form and try again.", 403) }

func (p FormProtection) parseBrowserForm(w http.ResponseWriter, r *http.Request) error {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	limit := p.MaxBytes
	if err == nil && media == "multipart/form-data" && p.MaxMultipartBytes != 0 {
		limit = p.MaxMultipartBytes
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if r.ContentLength > limit {
		return &http.MaxBytesError{Limit: limit}
	}
	if err != nil && r.Header.Get("Content-Type") != "" {
		return err
	}
	switch media {
	case "multipart/form-data":
		return r.ParseMultipartForm(min(limit, 1<<20))
	case "application/x-www-form-urlencoded":
		// net/http reads urlencoded bodies only on POST, PUT and PATCH.
		if r.Method == http.MethodDelete {
			copy := r.WithContext(r.Context())
			copy.Method = http.MethodPost
			err := copy.ParseForm()
			r.PostForm, r.Form = copy.PostForm, copy.Form
			return err
		}
	}
	return r.ParseForm()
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
