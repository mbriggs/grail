package web

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/http"
	"time"
)

// ServePrivate sends a representation with a content-derived validator.
// Authorize and select the viewer's exact bytes before calling it. A client
// may retain the result but must revalidate before reuse.
func ServePrivate(w http.ResponseWriter, r *http.Request, mediaType string, body []byte) {
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(body)))
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
}
