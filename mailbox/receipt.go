package mailbox

import (
	"bytes"
	"context"
)

// Receipt identifies one stored delivery. Its ID is local to the database
// and remains stable across attempts until the receipt is purged.
type Receipt struct {
	ID     int64
	source []byte
}

// Source returns a private copy of the exact submitted bytes, including
// the original headers and line endings. It does not consume the message.
func (r Receipt) Source() []byte { return bytes.Clone(r.source) }

func (Receipt) String() string     { return "mailbox.Receipt[redacted]" }
func (r Receipt) GoString() string { return r.String() }

type receiptKey struct{}

// Current returns the receipt from the routing handler's context.
// Retaining the receipt or its context also retains the entire message.
func Current(ctx context.Context) (Receipt, bool) {
	r, ok := ctx.Value(receiptKey{}).(Receipt)
	return r, ok
}
