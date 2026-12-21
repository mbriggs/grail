package mailbox

import (
	"context"
	"errors"
	"net/mail"
	"strings"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
)

var errReplyEngine = errors.New("mailbox: notification queue uses a different database engine")

type bounceReply struct {
	enqueue func(context.Context, record.Tx) error
	dialect arel.Dialect
}

func (*bounceReply) Error() string { return ErrBounce.Error() }
func (*bounceReply) Unwrap() error { return ErrBounce }

// Check the original headers before the handler can edit them. Ambiguous
// auto-response markers suppress replies. They never grant permission.
func suppressReply(h mail.Header) bool {
	if len(h["List-Id"]) > 0 {
		return true
	}
	for _, value := range h["Precedence"] {
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "bulk", "list", "junk":
			return true
		}
	}
	for _, value := range h["X-Auto-Response-Suppress"] {
		for _, token := range strings.Split(value, ",") {
			switch strings.ToLower(strings.TrimSpace(token)) {
			case "all", "autoreply", "oof":
				return true
			}
		}
	}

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
