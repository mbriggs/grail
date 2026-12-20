//go:build grail_sqlite

package mailbox

import (
	"testing"
)

var postgresReceipt func(*testing.T)

var postgresProtocols func(*testing.T)
