package cache

import (
	"context"
	"time"
)

// Distinguish an explicit empty version from the absence of a version.
type version struct {
	value   string
	present bool
}

func (v version) bytes() []byte {
	if !v.present {
		return nil
	}
	return []byte(v.value)
}

// WithVersion scopes value reads and writes to a revision. Unversioned
// entries match any request. Deletes and counters ignore the revision.
func (p Postgres) WithVersion(revision string) Postgres {
	p.version = version{revision, true}
	return p
}

// Versioned associates a revision with a single value in a bulk write.
type Versioned[T any] struct {
	Version string
	Value   T
}

// VersionedValue is the byte store specialization.
type VersionedValue = Versioned[[]byte]

// SetVersions writes independent revisions in one statement. Each key has a
// single physical entry. Explicit revisions override the store's version.
func (p Postgres) SetVersions(ctx context.Context, values map[string]VersionedValue, ttl time.Duration) (failure error) {
	ctx, op := begin(ctx, WriteMulti, len(values))
	defer op.finish(&failure)
	_, err := write(ctx, p, values, ttl, false)
	return err
}

// GetVersions checks each key against its own revision in one statement.
func (p Postgres) GetVersions(ctx context.Context, versions map[string]string) (map[string][]byte, error) {
	keys := versionKeys(versions)
	return p.read(ctx, keys, versions)
}

func versionKeys(versions map[string]string) []string {
	keys := make([]string, 0, len(versions))
	for key := range versions {
		keys = append(keys, key)
	}
	return keys
}
