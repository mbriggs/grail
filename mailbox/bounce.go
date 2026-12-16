package mailbox

import (
	"context"
	"errors"
	"net/mail"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record/sqlite"
)

// BounceWith rejects a message and requests one transactional notification.
// Return this error from a Router handler. Pass durable identifiers so the
// worker can authorize its recipient independently of the incoming headers.
// Automatic messages and delivery reports bounce without a notification.
func BounceWith[T any](queue job.Queue[T], value T) error {
	if queue == "" || string(queue) == string(route) {
		return errors.New("mailbox: invalid notification queue")
	}
	return &bounceReply{enqueue: func(ctx context.Context, tx pgx.Tx) error {
		return queue.Enqueue(ctx, tx, value)
	}}
}

var errReplyEngine = errors.New("mailbox: notification queue uses a different database engine")

type bounceReply struct {
	enqueueSQLite func(context.Context, *sqlite.Tx) error
	enqueue       func(context.Context, pgx.Tx) error
}

func (*bounceReply) Error() string { return ErrBounce.Error() }
func (*bounceReply) Unwrap() error { return ErrBounce }

// Check the original headers before the handler can edit them. Ambiguous
// auto-response markers suppress replies. They never grant permission.
func suppressReply(h mail.Header) bool {
	if values := h["Auto-Submitted"]; len(values) > 0 {
		key, _, _ := strings.Cut(values[0], ";")
		if len(values) != 1 || !strings.EqualFold(strings.TrimSpace(key), "no") {
			return true
		}
	}
	if paths := h["Return-Path"]; len(paths) > 0 {
		if _, err := mail.ParseAddress(paths[0]); len(paths) != 1 || err != nil {
			return true
		}
	}
	kind, _, _ := strings.Cut(h.Get("Content-Type"), ";")
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "multipart/report", "message/delivery-status", "message/disposition-notification", "message/global-delivery-status":
		return true
	}
	return false
}
