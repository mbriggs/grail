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
	servePrivate(w, r, mediaType, fmt.Sprintf(`"%x"`, sha256.Sum256(body)), bytes.NewReader(body))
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
			out, ok := w.(*buffer)
			if !ok || Token(r) != "" || setsCookie(w.Header()) {
				return errPublicCookie
			}
			out.public = true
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

var errPublicCookie = errors.New("web: public rendering requires buffered dispatch without cookies or form protection")

func setsCookie(h http.Header) bool {
	for key, values := range h {
		if strings.EqualFold(key, "Set-Cookie") && len(values) > 0 {
			return true
		}
	}
	return false
}

func servePrivate(w http.ResponseWriter, r *http.Request, mediaType, tag string, body io.ReadSeeker) {
	serveRepresentation(w, r, mediaType, tag, time.Time{}, false, body)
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
