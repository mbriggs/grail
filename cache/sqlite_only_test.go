//go:build grail_sqlite

package cache_test

import (
	"testing"
)

var postgresBatch func(*testing.T)

var postgresConditional func(*testing.T)
