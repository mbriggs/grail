package mailbox

import (
	"errors"
)

type receiptCase struct {
	name     string
	status   string
	results  []error
	attempts int
}

func receiptCases() []receiptCase {
	transient := errors.New("retry")
	return []receiptCase{
		{name: "success", attempts: 2, results: []error{nil}, status: "delivered"},
		{name: "retry", attempts: 2, results: []error{transient, nil}, status: "delivered"},
		{name: "reject", attempts: 2, results: []error{ErrBounce}, status: "bounced"},
		{name: "wrapped rejection", attempts: 2, results: []error{errors.Join(ErrBounce, nil)}, status: "bounced"},
		{name: "mixed failure", attempts: 2, results: []error{errors.Join(ErrBounce, transient), nil}, status: "delivered"},
		{name: "no retry", attempts: 1, results: []error{transient}, status: "failed"},
		{name: "third attempt", attempts: 3, results: []error{transient, transient, nil}, status: "delivered"},
		{name: "exhaust", attempts: 2, results: []error{transient, transient}, status: "failed"},
		{name: "malformed", attempts: 2, results: []error{ErrBounce}, status: "bounced"},
		{name: "missing boundary", attempts: 2, results: []error{ErrBounce}, status: "bounced"},
		{name: "duplicate type", attempts: 2, results: []error{ErrBounce}, status: "bounced"},
		{name: "invalid type", attempts: 2, results: []error{ErrBounce}, status: "bounced"},
	}
}

func (tc receiptCase) source() ([]byte, bool) {
	raw := []byte("To: ada@example.org\r\n\r\nhello")
	bad := map[string]string{
		"malformed":        "broken header",
		"missing boundary": "Content-Type: multipart/mixed",
		"duplicate type":   "Content-Type: text/plain\r\nContent-Type: text/html",
		"invalid type":     "Content-Type: text/plain; charset",
	}[tc.name]
	if bad != "" {
		raw = []byte(bad + "\r\n\r\nhello")
	}
	return raw, bad == ""
}
