// Package rails reads trusted string exports from Active Support Cache.
package rails

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"math"
	"time"
	"unicode/utf8"

	"github.com/mbriggs/grail/cache"
)

// Entry holds source bytes before Grail framing. A nil Version is
// unversioned. Zero ExpiresAt means the source has no expiration.
type Entry struct {
	ExpiresAt time.Time
	Version   *string
	Payload   []byte
}

// Import transcodes an entry into the destination format without replacing an existing key.
// A nil source uses the destination codec.
func Import[T any](ctx context.Context, destination cache.Values[T], key string, entry Entry, source cache.Codec[T]) (bool, error) {
	return destination.Import(ctx, key, entry.Payload, entry.Version, entry.ExpiresAt, source)
}

// DecodeString reads Active Support Cache::Coder string entries from
// trusted exports, after any Solid Cache decryption. The payload preserves
// original bytes and may alias data. The limit applies separately to the
// revision and payload.
// Versions preserve string bytes, including binary revisions. Arbitrary
// Ruby Marshal objects and named encodings are unsupported.
func DecodeString(data []byte, limit int) (Entry, error) {
	// Cache::Coder packs a two-byte signature followed by Ruby's CEl<.
	if len(data) < 15 || data[0] != 0 || data[1] != 0x11 {
		return Entry{}, cache.ErrCorrupt
	}
	kind := data[2]
	switch kind & 0x7f {
	case 2, 3, 4: // UTF-8, binary, US-ASCII
	default:
		return Entry{}, cache.ErrUnknownFormat
	}
	expiry := math.Float64frombits(binary.LittleEndian.Uint64(data[3:]))
	var entry Entry
	if expiry != -1 {
		deadline, err := railsExpiry(expiry)
		if err != nil {
			return Entry{}, err
		}
		entry.ExpiresAt = deadline
	}
	return entry.decodeBody(data[11:], kind, limit)
}

func (entry Entry) decodeBody(data []byte, kind byte, limit int) (Entry, error) {
	//nolint:gosec // The wire field is a signed little-endian int32, including the -1 sentinel.
	size := int(int32(binary.LittleEndian.Uint32(data)))
	data = data[4:]
	if size < -1 || size > len(data) {
		return Entry{}, cache.ErrCorrupt
	}
	if size >= 0 {
		if size > limit {
			return Entry{}, cache.ErrTooLarge
		}
		version, err := railsVersion(data[:size])
		if err != nil {
			return Entry{}, err
		}
		entry.Version = &version
		data = data[size:]
	}
	payload, err := railsPayload(data, kind&0x80 != 0, limit)
	if err != nil {
		return Entry{}, err
	}
	entry.Payload = payload
	return entry, nil
}

func railsExpiry(expiry float64) (time.Time, error) {
	if math.IsNaN(expiry) || expiry < 0 || expiry >= 253402300800 {
		return time.Time{}, cache.ErrCorrupt
	}
	seconds, fraction := math.Modf(expiry)
	return time.Unix(int64(seconds), int64(fraction*1e9)).UTC(), nil
}

func railsPayload(data []byte, compressed bool, limit int) ([]byte, error) {
	if len(data) > limit {
		return nil, cache.ErrTooLarge
	}
	if !compressed {
		return data, nil
	}
	payload, err := cache.Zlib{}.Decompress(data, limit)
	if err != nil && !errors.Is(err, cache.ErrTooLarge) && !errors.Is(err, cache.ErrCorrupt) {
		return nil, errors.Join(cache.ErrCorrupt, err)
	}
	return payload, err
}

// Cache::Coder.dump_version wraps binary, US-ASCII and signature-prefixed
// UTF-8 strings. Recognize only Marshal's literal string records. Never
// follow object links, interpret classes or load arbitrary attributes.
func railsVersion(data []byte) (string, error) {
	raw, serialized := bytes.CutPrefix(data, []byte("\x04\x08"))
	if !serialized {
		if !utf8.Valid(data) {
			return "", cache.ErrCorrupt
		}
		return string(data), nil
	}
	r := marshalRecord{data: raw}
	value, err := r.literal(len(raw))
	if err != nil {
		return "", err
	}
	if len(r.data) != 0 {
		return "", cache.ErrCorrupt
	}
	return string(value), nil
}

type marshalRecord struct {
	data []byte
}

func (r *marshalRecord) take(prefix string) bool {
	rest, ok := bytes.CutPrefix(r.data, []byte(prefix))
	r.data = rest
	return ok
}

func (r *marshalRecord) literal(limit int) ([]byte, error) {
	encoded := r.take("I")
	if len(r.data) == 0 {
		return nil, cache.ErrCorrupt
	}
	if !r.take(`"`) {
		return nil, cache.ErrUnknownFormat
	}
	value, err := r.field(limit)
	if err != nil || !encoded {
		return value, err
	}
	const symbol = "\x06:\x06E"
	if bytes.HasPrefix([]byte(symbol), r.data) {
		return nil, cache.ErrCorrupt
	}
	if !r.take(symbol) || !(r.take("T") || r.take("F")) {
		return nil, cache.ErrUnknownFormat
	}
	return value, nil
}

// Check the canonical unsigned Marshal length before slicing or allocating.
func (r *marshalRecord) field(limit int) ([]byte, error) {
	raw := r.data
	if len(raw) == 0 {
		return nil, cache.ErrCorrupt
	}
	tag := raw[0]
	raw = raw[1:]
	var size uint32
	switch {
	case tag == 0:
	case tag >= 6 && tag <= 127:
		size = uint32(tag - 5)
	case tag <= 4 && len(raw) >= int(tag):
		var buf [4]byte
		copy(buf[:], raw[:tag])
		size = binary.LittleEndian.Uint32(buf[:])
		if size < 123 || raw[tag-1] == 0 {
			return nil, cache.ErrCorrupt
		}
		raw = raw[tag:]
	default:
		return nil, cache.ErrCorrupt
	}
	if uint64(size) > uint64(len(raw)) {
		return nil, cache.ErrCorrupt
	}
	if int(size) > limit {
		return nil, cache.ErrTooLarge
	}
	r.data = raw[size:]
	return raw[:size:size], nil
}
