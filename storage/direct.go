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
	for _, c := range b.Media {
		if c < ' ' || c > '~' {
			return DirectUpload{}, ErrInvalidUpload
		}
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

// Respond returns the upload URL and a separate signed attachment ID
// to activestorage.js. Both values must be issued by the application.
func (u DirectUpload) Respond(w http.ResponseWriter, signedID, putURL string) error {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	return json.MarshalEncode(jsontext.NewEncoder(w, jsontext.EscapeForHTML(true)), map[string]any{
		"signed_id":     signedID,
		"direct_upload": map[string]any{"url": putURL, "headers": map[string]string{"Content-Type": u.Media}},
	})
}

// Accepts checks PUT headers after signature verification. Bound the body
// independently and check its actual size and digest before publication.
func (u DirectUpload) Accepts(r *http.Request) bool {
	media := r.Header.Values("Content-Type")
	return r.Method == http.MethodPut && u.Size > 0 && r.ContentLength == u.Size &&
		len(media) == 1 && u.Media != "" && media[0] == u.Media
}
