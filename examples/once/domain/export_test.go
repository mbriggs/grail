package domain

import (
	"context"
	"database/sql"
	"net/http"
	"net/netip"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/webpush"
)

// Exercise the production worker with only DNS and network I/O replaced.
func CapturePush(db *sql.DB, sender *webpush.Sender, send func(*http.Request, netip.Addr) error) job.Poll {
	return provider{sender, publicAnswer, send}.poll(db)
}

func RegisterBrowser(ctx context.Context, db *sql.DB, token string, s PushSubscription) error {
	return s.register(ctx, db, token, publicAnswer)
}
