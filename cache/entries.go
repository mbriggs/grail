package cache

import (
	"crypto/sha256"
	"time"

	"github.com/mbriggs/grail/cache/internal/counter"
)

// Short keys and digested keys have disjoint representations. The bound
// keeps arbitrary binary strings within PostgreSQL's B-tree tuple limit.
func entryKey(key string) []byte {
	if len(key) <= 1024 {
		return append([]byte{0}, key...)
	}
	hash := sha256.Sum256([]byte(key))
	return append([]byte{1}, hash[:]...)
}

func validateTTL(ttl time.Duration) error {
	return counter.ValidateTTL(ttl)
}
