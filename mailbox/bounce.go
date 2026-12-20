package mailbox

import (
	"context"
	"errors"
	"net/mail"
	"strings"
)

var errReplyEngine = errors.New("mailbox: notification queue uses a different database engine")

type bounceReply[Tx any] struct {
	enqueue func(context.Context, Tx) error
}

func (*bounceReply[Tx]) notification() {}
func (*bounceReply[Tx]) Error() string { return ErrBounce.Error() }
func (*bounceReply[Tx]) Unwrap() error { return ErrBounce }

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
