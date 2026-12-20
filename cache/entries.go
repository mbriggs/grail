package cache

import (
	"crypto/sha256"
	"errors"
	"time"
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
	if ttl < 0 || (ttl > 0 && ttl < time.Microsecond) {
		return errors.New("cache: expiry must be zero or at least a microsecond")
	}
	return nil
}
