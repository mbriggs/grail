package job

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record"
)

var (
	// ErrSerialization marks arguments that could not be encoded for storage.
	ErrSerialization = jobrun.ErrSerialization
	// ErrDeserialization includes invalid JSON values and failed record lookups.
	ErrDeserialization = jobrun.ErrDeserialization
	// ErrInvalidPayload parks a malformed payload unless a rule handles it.
	ErrInvalidPayload = jobrun.ErrInvalidPayload
	// ErrRecordNotFound distinguishes a deleted reference from a transient error.
	ErrRecordNotFound = errors.New("job: referenced record not found")
)

// Check identifiers before JSON encoding can silently replace malformed
// UTF-8. PostgreSQL text also excludes NUL.
func validText(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

func marshalCopyPayload(value any) (data []byte, err error) {
	// COPY runs the source on a pgx goroutine, outside the caller's recovery.
	defer func() {
		if recover() != nil {
			data, err = nil, fmt.Errorf("%w: JSON marshaler panicked", ErrSerialization)
		}
	}()
	return marshalPayload(value)
}

func marshalPayload(value any) ([]byte, error) {
	data, err := jobrun.Encode(value)
	if err != nil {
		return nil, err
	}
	if hasJSONNUL(data) {
		return nil, fmt.Errorf("%w: PostgreSQL JSONB cannot store NUL", ErrSerialization)
	}
	return data, nil
}

// json.Marshal has already checked syntax. A backslash escapes the next
// byte, so a literal backslash followed by u0000 must survive unchanged.
func hasJSONNUL(data []byte) bool {
	for {
		i := bytes.IndexByte(data, '\\')
		if i < 0 {
			return false
		}
		if bytes.HasPrefix(data[i+1:], []byte("u0000")) {
			return true
		}
		data = data[i+2:]
	}
}

func unmarshalPayload(data []byte, dest any) error {
	return jobrun.Decode(data, dest)
}

// Reference persists only a key. Load the current row inside Runner.Resolve.
// M identifies the model even when several models have the same key type.
type Reference[M, K any] struct {
	key    K
	set    bool
	Record *M
}

// Ref captures a key, including a valid zero key. Use a key from a saved row.
func Ref[M, K any](key K) Reference[M, K] { return Reference[M, K]{key: key, set: true} }

func (r Reference[M, K]) Key() (K, bool) { return r.key, r.set }

func (r Reference[M, K]) MarshalJSON() ([]byte, error) {
	if !r.set {
		return nil, errors.New("job: missing reference key")
	}
	data, err := json.Marshal(r.key)
	if err == nil && bytes.Equal(data, []byte("null")) {
		return nil, errors.New("job: null reference key")
	}
	return data, err
}

func (r *Reference[M, K]) UnmarshalJSON(data []byte) error {
	*r = Reference[M, K]{}
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return errors.New("job: null reference key")
	}
	var key K
	if err := json.Unmarshal(data, &key); err != nil {
		return err
	}
	*r = Ref[M](key)
	return nil
}

func lookupError(err error) error {
	// A missing record can be discarded. Never hide a second failure.
	if errtree.Single(err, nil) && errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %w", ErrRecordNotFound, err)
	}
	return err
}

// Load accepts a generated finder or an application lookup with additional
// ownership checks. Pass the handler transaction or an explicit external pool.
func (r *Reference[M, K]) Load(ctx context.Context, db record.DB, find func(context.Context, record.DB, K) (M, error)) error {
	return r.Resolve(func(key K) (M, error) { return find(ctx, db, key) })
}

// Resolve loads the current record by key, clearing any previous result first.
func (r *Reference[M, K]) Resolve(find func(K) (M, error)) error {
	r.Record = nil
	if !r.set {
		return fmt.Errorf("%w: missing reference key", ErrInvalidPayload)
	}
	row, err := find(r.key)
	if err != nil {
		return lookupError(err)
	}
	r.Record = &row
	return nil
}

// LoadMany resolves distinct keys in first-seen order. Every input must
// resolve before any records are exposed. Repeated keys share a pointer.
func LoadMany[M any, K comparable](ctx context.Context, db record.DB, refs []Reference[M, K], find func(context.Context, record.DB, []K) (map[K]*M, error)) error {
	return ResolveMany(refs, func(keys []K) (map[K]*M, error) { return find(ctx, db, keys) })
}

// ResolveMany passes distinct keys to a single lookup and attaches records
// in input order only when every key resolved.
func ResolveMany[M any, K comparable](refs []Reference[M, K], find func([]K) (map[K]*M, error)) error {
	if len(refs) == 0 {
		return nil
	}
	for i := range refs {
		refs[i].Record = nil
	}
	seen := make(map[K]bool, len(refs))
	keys := make([]K, 0, len(refs))
	for _, r := range refs {
		if !r.set {
			return fmt.Errorf("%w: missing reference key", ErrInvalidPayload)
		}
		if !seen[r.key] {
			seen[r.key] = true
			keys = append(keys, r.key)
		}
	}
	rows, err := find(keys)
	if err != nil {
		return lookupError(err)
	}
	for _, r := range refs {
		if rows[r.key] == nil {
			return ErrRecordNotFound
		}
	}
	for i := range refs {
		refs[i].Record = rows[refs[i].key]
	}
	return nil
}
