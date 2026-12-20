// Package mailbox receives and routes inbound mail using transactional jobs.
package mailbox

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/mail"
	"strings"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

const route job.Queue[int64] = "grail.mailbox.route"

func serveRelay(w http.ResponseWriter, r *http.Request, configured bool, secret string, maxBytes int64, receive func(context.Context, []byte) (bool, error)) {
	if !configured || secret == "" || maxBytes <= 0 || !web.IsHTTPS(r) {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	user, password, ok := r.BasicAuth()
	passwordHash, secretHash := sha256.Sum256([]byte(password)), sha256.Sum256([]byte(secret))
	if len(r.Header.Values("Authorization")) != 1 || !ok || user != "actionmailbox" || subtle.ConstantTimeCompare(passwordHash[:], secretHash[:]) != 1 {
		w.Header().Set("WWW-Authenticate", `Basic realm="Action Mailbox"`)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if len(r.Header.Values("Content-Type")) != 1 || err != nil || kind != "message/rfc822" {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	receiveRelay(w, r, maxBytes, receive)
}
func receiveRelay(w http.ResponseWriter, r *http.Request, maxBytes int64, receive func(context.Context, []byte) (bool, error)) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBytes))
	var large *http.MaxBytesError
	switch {
	case errors.As(err, &large):
		w.WriteHeader(http.StatusRequestEntityTooLarge)
	case err != nil || len(raw) == 0:
		w.WriteHeader(http.StatusBadRequest)
	default:
		if _, err := receive(r.Context(), raw); err != nil {
			if r.Context().Err() == nil {
				reportFailure(r.Context(), "grail.mailbox.relay", err, nil)
			}
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

var ErrBounce = errors.New("mailbox: unroutable message")

func reportFailure(ctx context.Context, source string, cause error, fields report.Fields) {
	if !report.Enabled(ctx) {
		ctx = report.WithSubscriber(ctx, "log", report.Log(nil, "receipt_id"))
	}
	report.Send(context.WithoutCancel(ctx), cause, report.Options{Source: source, Unhandled: true, Fields: fields})
}

// A bounce only settles a delivery when no other failure needs a retry.
func bounceOnly(err error) bool {
	return errtree.Single(err, func(cause error) bool { return cause == ErrBounce })
}

// Check the top-level MIME declaration before handing the raw body to
// the application. The handler chooses whether and how to decode parts.
func validContentType(h mail.Header) bool {
	types := h["Content-Type"]
	if len(types) == 0 {
		return true
	}
	kind, params, err := mime.ParseMediaType(types[0])
	if len(types) != 1 || err != nil || !strings.Contains(kind, "/") {
		return false
	}
	return !strings.HasPrefix(kind, "multipart/") || params["boundary"] != ""
}

// Router uses job.Rule defaults for attempts and delay. The receipt owns
// the terminal transitions, including immediate rejection on ErrBounce.
type Router struct {
	Attempts int
	Wait     job.Delay
}

func routeSource[Tx any](ctx context.Context, tx Tx, receipt Receipt, handle func(context.Context, Tx, *mail.Message) error) error {
	msg, err := mail.ReadMessage(bytes.NewReader(receipt.source))
	if err != nil || !validContentType(msg.Header) {
		return ErrBounce
	}
	suppress := suppressReply(msg.Header)
	ctx = context.WithValue(ctx, receiptKey{}, receipt)
	if err := handle(ctx, tx, msg); err != nil {
		if suppress && bounceOnly(err) {
			return ErrBounce
		}
		return err
	}
	return nil
}
