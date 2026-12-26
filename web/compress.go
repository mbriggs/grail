package web

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"strings"
	"sync"
)

func compressible(mediaType string, size int) bool {
	kind, _, _ := strings.Cut(mediaType, ";")
	switch kind {
	case JSON, "application/javascript", "application/xml", "image/svg+xml":
	default:
		if !strings.HasPrefix(kind, "text/") && !strings.HasSuffix(kind, "+json") && !strings.HasSuffix(kind, "+xml") {
			return false
		}
	}
	return size >= 1024
}

// A writer holds most of a megabyte, so use it again.
var gzipWriters = sync.Pool{New: func() any {
	w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
	return w
}}

func gzipTo(out io.Writer, data []byte) error {
	w := gzipWriters.Get().(*gzip.Writer)
	defer gzipWriters.Put(w)
	w.Reset(out)
	if _, err := w.Write(data); err != nil {
		return err
	}
	return w.Close()
}

// compressAsset returns nil if the file is better sent as it is.
func compressAsset(mediaType string, body []byte) []byte {
	if !compressible(mediaType, len(body)) {
		return nil
	}
	var out bytes.Buffer
	if gzipTo(&out, body) != nil || out.Len() >= len(body) {
		return nil
	}
	return bytes.Clone(out.Bytes())
}

// gzipped prepares to serve a complete encoded file. A multipart range wrapper is not
// gzip.
func gzipped(w http.ResponseWriter, r *http.Request) (http.ResponseWriter, *http.Request) {
	if r.Header.Get("Range") != "" {
		r = r.Clone(r.Context())
		r.Header.Del("Range")
	}
	return gzipWriter{w}, r
}

// Set the encoding only after ServeContent accepts the preconditions.
// A 412 has no compressed body and a 304 carries only the validator.
type gzipWriter struct{ http.ResponseWriter }

func (w gzipWriter) WriteHeader(status int) {
	if status == http.StatusOK {
		w.Header().Del("Accept-Ranges")
		w.Header().Set("Content-Encoding", "gzip")
	}
	w.ResponseWriter.WriteHeader(status)
}

// An explicit coding overrides the wildcard. Identity remains a fallback
// unless the client excludes it or gives it an explicit preference.
func acceptedEncoding(lines []string) string {
	gz, identity, star := -1, -1, -1
	for _, line := range lines {
		for item := range strings.SplitSeq(line, ",") {
			name, q := parseRange(item)
			switch strings.ToLower(name) {
			case "gzip", "x-gzip":
				gz = max(gz, q)
			case "identity":
				identity = max(identity, q)
			case "*":
				star = max(star, q)
			}
		}
	}
	if gz < 0 {
		gz = star
	}
	if gz > 0 && gz >= identity {
		return "gzip"
	}
	if identity == 0 || identity < 0 && star == 0 {
		return ""
	}
	return "identity"
}
