//go:build grail_sqlite

package job_test

import (
	"testing"
)

var postgresCapacity func(*testing.T) capacityStore
