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

// Revalidate returns a private response. Authorize first. The renderer runs
// only when the browser needs the bytes. Supply a version identifying every
// input, a last modification time with HTTP second precision, or both.
func (c *Controller) Revalidate(mediaType string, version []byte, modified time.Time, render func(io.Writer) error) Response {
	if c.Notice+c.Alert != "" && render != nil {
		return always(mediaType, render)
	}
	return revalidate(c.Request, mediaType, version, modified, false, render)
}

// RevalidatePublic allows shared caches to revalidate a viewer-independent
// response. Use it outside form protection and without cookies.
func (c *Controller) RevalidatePublic(mediaType string, version []byte, modified time.Time, render func(io.Writer) error) Response {
	return revalidate(c.Request, mediaType, version, modified, true, render)
}

func revalidate(r *http.Request, mediaType string, version []byte, modified time.Time, public bool, render func(io.Writer) error) Response {
	return func(w http.ResponseWriter) error {
		if r == nil || render == nil || len(version) == 0 && modified.IsZero() {
			return errors.New("web: conditional response needs a validator and renderer")
		}
		prefix := "v1"
		if public {
			if err := stagePublic(w, r); err != nil {
				return err
			}
			prefix = "public-v1"
		}
		var tag string
		if len(version) > 0 {
			tag = fmt.Sprintf(`"%s-%x"`, prefix, sha256.Sum256(version))
		}
		body := &lazyBody{render: render}
		serveRepresentation(w, r, mediaType, tag, modified, public, body)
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
//
// Text, JSON and XML of a kilobyte or more are sent with gzip to a client that takes it.
// That client gets the whole body even if it asks for a range. Private responses need
// Controller.Compress, since the size of one can give away a secret in it.
func (p PublicCache) Bytes(r *http.Request, mediaType string, data []byte) Response {
	if mediaType == "" {
		mediaType = "application/octet-stream"
	}
	return p.Serve(r, data, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", mediaType)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		var body io.ReadSeeker = bytes.NewReader(data)
		if compressible(mediaType, len(data)) {
			vary(w.Header(), "Accept-Encoding")
			if acceptedEncoding(r.Header.Values("Accept-Encoding")) == "gzip" {
				// The tag follows from the data, so a 304 needs no compression.
				w.Header().Set("ETag", strings.TrimSuffix(w.Header().Get("ETag"), `"`)+`-gzip"`)
				w, r = gzipped(w, r)
				body = &lazyBody{render: func(out io.Writer) error { return gzipTo(out, data) }}
			}
		}
		http.ServeContent(w, r, "", time.Time{}, body)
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
	err    error
	render func(io.Writer) error
	data   bytes.Reader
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
