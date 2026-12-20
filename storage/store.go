package storage

import (
	"context"
	"io"
)

// Store holds immutable originals under server-issued keys. The application
// allocates each key once, authorizes access and serializes attachment with
// removal. Disk reserves keys on the filesystem. A bucket uses a reservation
// in the application's database.
type Store interface {
	// Owns checks the key format and prefix, independent of existence.
	Owns(key string) bool
	// Put never replaces a published object. A false result with no error
	// means another writer won. Verify the stored content before attaching it.
	Put(ctx context.Context, key string, data []byte) (created bool, err error)
	Stat(ctx context.Context, key string) (ObjectInfo, error)
	// Open returns a reader at offset zero. The caller closes it.
	Open(ctx context.Context, key string) (io.ReadSeekCloser, error)
	// Remove is idempotent. Never reuse a removed key.
	Remove(ctx context.Context, key string) error
}

// ObjectInfo describes a published original. ETag is empty on local disk.
type ObjectInfo struct {
	ETag string
	Size int64
}
