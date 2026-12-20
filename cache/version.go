package cache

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

// Versioned associates a revision with a single value in a bulk write.
type Versioned[T any] struct {
	Version string
	Value   T
}

// VersionedValue is the byte store specialization.
type VersionedValue = Versioned[[]byte]

func versionKeys(versions map[string]string) []string {
	keys := make([]string, 0, len(versions))
	for key := range versions {
		keys = append(keys, key)
	}
	return keys
}
