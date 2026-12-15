package web

import (
	"context"
	"crypto/rand"
	"net/http"

	"github.com/mbriggs/grail/report"
)

type requestIDKey struct{}

// RequestIDs gives each request a fresh opaque identifier, returned in
// X-Request-ID and available to error subscribers as request_id. Mount
// outside ReportErrors. Incoming headers never choose a log identifier.
func RequestIDs(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := rand.Text()
		w.Header().Set("X-Request-ID", id)
		ctx := context.WithValue(r.Context(), requestIDKey{}, id)
		ctx = report.WithFields(ctx, report.Fields{"request_id": id})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RequestID returns the identifier assigned by RequestIDs, or "".
func RequestID(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}
