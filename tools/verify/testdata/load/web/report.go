package web

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"example.org/shop/domain"
	"github.com/mbriggs/grail/record"
)

// report holds one connection for 300 ms, as a slow query does.
func report(db record.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		total, err := record.Transaction(r.Context(), db, func(db record.Tx) (int64, error) {
			if _, err := domain.Products.Count(r.Context(), db); err != nil {
				return 0, err
			}
			if err := wait(r.Context(), 300*time.Millisecond); err != nil {
				return 0, err
			}
			return domain.Products.Count(r.Context(), db)
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_, _ = fmt.Fprintf(w, "%d products", total)
	}
}

func wait(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}
