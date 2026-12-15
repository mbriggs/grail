package web

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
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
	return func(w http.ResponseWriter) error {
		if len(version) == 0 || render == nil {
			return errors.New("web: private response needs a version and renderer")
		}
		body := &lazyBody{render: render}
		servePrivate(w, r, mediaType, fmt.Sprintf(`"v1-%x"`, sha256.Sum256(version)), body)
		// ServeContent turns a failed seek into an HTTP error. Have Send
		// discard that staged response and return the original render failure.
		return body.err
	}
}

func servePrivate(w http.ResponseWriter, r *http.Request, mediaType, tag string, body io.ReadSeeker) {
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("ETag", tag)
	http.ServeContent(w, r, "", time.Time{}, body)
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
