//go:build grail_sqlite

package cable

import "testing"

var postgresShared func(*testing.T)

var postgresEncrypted func(*testing.T)

var postgresRetention func(*testing.T)
