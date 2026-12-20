package storage

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"mime"
	"net/http"
	"strings"

	"golang.org/x/net/http/httpguts"
)

// DirectUpload describes the exact bytes a signed PUT may publish.
// Sign it with a server-selected key and a short expiry. It does not
// authorize attaching the file to a record.
type DirectUpload struct {
	// Filename is optional display metadata. Keep it out of signed PUT URLs.
	Filename string `json:"-"`
	Media    string
	Size     int64
	Digest   [sha256.Size]byte
}

// ErrInvalidUpload indicates missing or invalid blob metadata.
var ErrInvalidUpload = errors.New("storage: invalid direct upload")

// ParseDirectUpload reads metadata from a bounded Active Storage JSON
// request with data-checksum-algorithm="sha256". The application chooses
// allowed types and a positive byte limit. Client filenames and metadata
// never select the storage key.
func ParseDirectUpload(data []byte, limit int64) (DirectUpload, error) {
	var req struct {
		Blob struct {
			Filename string `json:"filename"`
			Size     int64  `json:"byte_size"`
			Checksum string `json:"checksum"`
			Media    string `json:"content_type"`
		} `json:"blob"`
	}
	if err := json.Unmarshal(data, &req); err != nil {
		return DirectUpload{}, err
	}
	b := req.Blob
	// XMLHttpRequest trims HTTP whitespace and accepts only byte strings.
	// Keep the signed value identical on the wire.
	if b.Size < 1 || b.Size > limit || strings.TrimSpace(b.Media) != b.Media {
		return DirectUpload{}, ErrInvalidUpload
	}
	if !visibleASCII(b.Media) {
		return DirectUpload{}, ErrInvalidUpload
	}
	if media, _, err := mime.ParseMediaType(b.Media); err != nil || !strings.Contains(media, "/") {
		return DirectUpload{}, ErrInvalidUpload
	}
	digest, err := base64.StdEncoding.Strict().DecodeString(strings.TrimPrefix(b.Checksum, "sha256:"))
	if err != nil || len(digest) != sha256.Size || b.Checksum != "sha256:"+base64.StdEncoding.EncodeToString(digest) {
		return DirectUpload{}, ErrInvalidUpload
	}
	return DirectUpload{Filename: Filename(b.Filename), Media: b.Media, Size: b.Size, Digest: [sha256.Size]byte(digest)}, nil
}

// UploadOptions describes a browser PUT to a signed URL. Headers must be
// safe to disclose to the browser. Verify tells a cooperating client to
// request independent server verification after the PUT.
type UploadOptions struct {
	Headers map[string]string
	Verify  bool
}

// Respond returns the upload URL and a separate signed attachment ID
// to activestorage.js. Both values must be issued by the application.
// It accepts at most one set of additional PUT headers and verification options.
func (u DirectUpload) Respond(w http.ResponseWriter, signedID, putURL string, options ...UploadOptions) error {
	var opts UploadOptions
	switch len(options) {
	case 0:
	case 1:
		opts = options[0]
	default:
		return ErrInvalidUpload
	}
	headers, err := u.putHeaders(opts.Headers)
	if err != nil {
		return err
	}
	body := map[string]any{
		"signed_id":     signedID,
		"direct_upload": map[string]any{"url": putURL, "headers": headers},
	}
	if opts.Verify {
		body["verify"] = true
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	return json.MarshalEncode(jsontext.NewEncoder(w, jsontext.EscapeForHTML(true)), body)
}

func (u DirectUpload) putHeaders(extra map[string]string) (map[string]string, error) {
	headers := map[string]string{"Content-Type": u.Media}
	for name, value := range extra {
		if !httpguts.ValidHeaderFieldName(name) || value != strings.TrimSpace(value) || !visibleASCII(value) {
			return nil, ErrInvalidUpload
		}
		key := http.CanonicalHeaderKey(name)
		switch key {
		case "Authorization", "Cookie", "Proxy-Authorization", "Host", "Content-Length", "Transfer-Encoding":
			return nil, ErrInvalidUpload
		}
		if _, duplicate := headers[key]; duplicate {
			return nil, ErrInvalidUpload
		}
		headers[key] = value
	}
	return headers, nil
}

func visibleASCII(value string) bool {
	for _, c := range value {
		if c < ' ' || c > '~' {
			return false
		}
	}
	return true
}

// Accepts checks PUT headers after signature verification. Bound the body
// independently and check its actual size and digest before publication.
func (u DirectUpload) Accepts(r *http.Request) bool {
	media := r.Header.Values("Content-Type")
	return r.Method == http.MethodPut && u.Size > 0 && r.ContentLength == u.Size &&
		len(media) == 1 && u.Media != "" && media[0] == u.Media
}
