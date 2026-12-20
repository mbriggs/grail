//go:build grail_sqlite

package actioncable_test

import "testing"

var postgresReplay func(*testing.T, string)

var postgresSwitch func(*testing.T, string)

var postgresRetention func(*testing.T)
