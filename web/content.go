package web

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ServePrivate sends a representation with a content-derived validator.
// Authorize and select the viewer's exact bytes before calling it. A client
// may retain the result but must revalidate before reuse.
func ServePrivate(w http.ResponseWriter, r *http.Request, mediaType string, body []byte) {
	serveRepresentation(w, r, mediaType, fmt.Sprintf(`"%x"`, sha256.Sum256(body)), time.Time{}, false, bytes.NewReader(body))
}

// Private returns a buffered response that checks preconditions before
// rendering. Authorize first. The version must identify the exact bytes,
// including viewer-specific controls, template revisions and helper changes.
// When that is impractical, use ServePrivate with the rendered body.
func Private(r *http.Request, mediaType string, version []byte, render func(io.Writer) error) Response {
	return Conditional{Version: version}.Render(r, mediaType, render)
}

// Conditional validates a representation before rendering it. Version
// identifies the exact bytes. LastModified must cover all display inputs
// even for clients that send only a date, at HTTP second precision.
// Supply at least one. Public opts into shared cache revalidation and
// requires a viewer-independent response outside FormProtection.
type Conditional struct {
	Version      []byte
	LastModified time.Time
	Public       bool
}

// Render returns a buffered response. Authorize before returning it.
// Use Send or controller dispatch so cookie checks include After filters.
func (c Conditional) Render(r *http.Request, mediaType string, render func(io.Writer) error) Response {
	return func(w http.ResponseWriter) error {
		if render == nil || len(c.Version) == 0 && c.LastModified.IsZero() {
			return errors.New("web: conditional response needs a validator and renderer")
		}
		prefix := "v1"
		if c.Public {
			if err := stagePublic(w, r); err != nil {
				return err
			}
			prefix = "public-v1"
		}
		var tag string
		if len(c.Version) > 0 {
			tag = fmt.Sprintf(`"%s-%x"`, prefix, sha256.Sum256(c.Version))
		}
		body := &lazyBody{render: render}
		serveRepresentation(w, r, mediaType, tag, c.LastModified, c.Public, body)
		// ServeContent turns a failed seek into an HTTP error. Have Send
		// discard that staged response and return the original render failure.
		return body.err
	}
}

// PublicCache allows shared caches to reuse a viewer-independent file.
// MaxAge must be positive. Both durations use whole seconds.
type PublicCache struct {
	MaxAge               time.Duration
	StaleWhileRevalidate time.Duration
}

// Bytes serves viewer-independent bytes with a strong ETag, conditional
// requests and range support. Keep data unchanged through dispatch. Use a
// trusted media type. An empty type defaults to application/octet-stream.
func (p PublicCache) Bytes(r *http.Request, mediaType string, data []byte) Response {
	if mediaType == "" {
		mediaType = "application/octet-stream"
	}
	return p.Serve(r, data, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", mediaType)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
	})
}

// Serve sets the cache policy and a strong ETag derived from the exact
// representation. The handler should serve those bytes with http.ServeContent
// or an equivalent that honors preconditions. Use buffered dispatch outside
// FormProtection. Cookies in the staged response fail the request.
func (p PublicCache) Serve(r *http.Request, data []byte, serve http.HandlerFunc) Response {
	return func(w http.ResponseWriter) error {
		if serve == nil || p.MaxAge <= 0 || p.StaleWhileRevalidate < 0 || p.MaxAge%time.Second != 0 || p.StaleWhileRevalidate%time.Second != 0 {
			return errors.New("web: public cache needs a handler, positive max age and whole nonnegative seconds")
		}
		if err := stagePublic(w, r); err != nil {
			return err
		}
		policy := fmt.Sprintf("public, max-age=%d", p.MaxAge/time.Second)
		if p.StaleWhileRevalidate > 0 {
			policy += fmt.Sprintf(", stale-while-revalidate=%d", p.StaleWhileRevalidate/time.Second)
		}
		w.Header().Set("Cache-Control", policy)
		w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(data)))
		serve(w, r)
		return nil
	}
}

func stagePublic(w http.ResponseWriter, r *http.Request) error {
	out, ok := w.(*buffer)
	if !ok || Token(r) != "" || setsCookie(w.Header()) {
		return errPublicCookie
	}
	out.public = true
	return nil
}

var errPublicCookie = errors.New("web: public rendering requires buffered dispatch without cookies or form protection")

func setsCookie(h http.Header) bool {
	for key, values := range h {
		if strings.EqualFold(key, "Set-Cookie") && len(values) > 0 {
			return true
		}
	}
	return false
}

func serveRepresentation(w http.ResponseWriter, r *http.Request, mediaType, tag string, modified time.Time, public bool, body io.ReadSeeker) {
	h := w.Header()
	h.Set("Content-Type", mediaType)
	policy := "private, no-cache"
	if public {
		policy = "public, no-cache"
	}
	h.Set("Cache-Control", policy)
	h.Del("ETag")
	h.Del("Last-Modified")
	if tag != "" {
		h.Set("ETag", tag)
	}
	if !modified.IsZero() && tag != "" {
		w = validatedWriter{w, modified}
	}
	// ServeContent reserves the exact Unix epoch for an absent date.
	// One nanosecond preserves the same HTTP second and its comparisons.
	if modified.Equal(time.Unix(0, 0)) {
		modified = modified.Add(time.Nanosecond)
	}
	http.ServeContent(w, r, "", modified, body)
}

// ServeContent omits Last-Modified on a 304 carrying an ETag.
// Keep both validators on revalidation, as Action Controller does.
type validatedWriter struct {
	http.ResponseWriter
	modified time.Time
}

func (w validatedWriter) WriteHeader(status int) {
	if status == http.StatusNotModified {
		w.Header().Set("Last-Modified", w.modified.UTC().Format(http.TimeFormat))
	}
	w.ResponseWriter.WriteHeader(status)
}

// Let net/http own precondition ordering, range handling and HEAD.
// ServeContent consults the reader only when it needs the representation.
type lazyBody struct {
	render func(io.Writer) error
	data   bytes.Reader
	err    error
}

func (b *lazyBody) load() error {
	if b.render != nil {
		var data bytes.Buffer
		b.err = b.render(&data)
		b.data.Reset(data.Bytes())
		b.render = nil
	}
	return b.err
}

func (b *lazyBody) Seek(offset int64, whence int) (int64, error) {
	if err := b.load(); err != nil {
		return 0, err
	}
	return b.data.Seek(offset, whence)
}

func (b *lazyBody) Read(p []byte) (int, error) {
	if err := b.load(); err != nil {
		return 0, err
	}
	return b.data.Read(p)
}
