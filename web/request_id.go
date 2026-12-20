package web

import (
	"context"
	"crypto/rand"
	"net/http"

	"github.com/mbriggs/grail/internal/requestid"
	"github.com/mbriggs/grail/report"
)

// RequestIDs gives each request a fresh opaque identifier, returned in
// X-Request-ID and available to error subscribers as request_id. Mount
// outside ReportErrors. Incoming headers never choose a log identifier.
// Nested stacks serving the same response retain the outer request ID.
func RequestIDs(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id := RequestID(r.Context()); id != "" && w.Header().Get("X-Request-ID") == id {
			next.ServeHTTP(w, r)
			return
		}
		id := rand.Text()
		w.Header().Set("X-Request-ID", id)
		ctx := requestid.With(r.Context(), id)
		ctx = report.WithFields(ctx, report.Fields{"request_id": id})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RequestID returns the identifier assigned by RequestIDs, or "".
func RequestID(ctx context.Context) string {
	return requestid.Get(ctx)
}
