package cache

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"time"
	"unicode/utf8"
)

// DecodeRailsString reads Active Support Cache::Coder string entries from
// trusted exports, after any Solid Cache decryption. The payload preserves
// original bytes and may alias data. The limit applies separately to the
// revision and payload.
// Versions preserve string bytes, including binary revisions. Arbitrary
// Ruby Marshal objects and named encodings are unsupported.
func DecodeRailsString(data []byte, limit int) (ImportEntry, error) {
	// Cache::Coder packs a two-byte signature followed by Ruby's CEl<.
	if len(data) < 15 || data[0] != 0 || data[1] != 0x11 {
		return ImportEntry{}, ErrCorrupt
	}
	kind := data[2]
	switch kind & 0x7f {
	case 2, 3, 4: // UTF-8, binary, US-ASCII
	default:
		return ImportEntry{}, ErrUnknownFormat
	}
	expiry := math.Float64frombits(binary.LittleEndian.Uint64(data[3:]))
	var entry ImportEntry
	if expiry != -1 {
		deadline, err := railsExpiry(expiry)
		if err != nil {
			return ImportEntry{}, err
		}
		entry.ExpiresAt = deadline
	}
	return entry.decodeBody(data[11:], kind, limit)
}

func (entry ImportEntry) decodeBody(data []byte, kind byte, limit int) (ImportEntry, error) {
	//nolint:gosec // The wire field is a signed little-endian int32, including the -1 sentinel.
	size := int(int32(binary.LittleEndian.Uint32(data)))
	data = data[4:]
	if size < -1 || size > len(data) {
		return ImportEntry{}, ErrCorrupt
	}
	if size >= 0 {
		if size > limit {
			return ImportEntry{}, ErrTooLarge
		}
		version, err := railsVersion(data[:size])
		if err != nil {
			return ImportEntry{}, err
		}
		entry.Version = &version
		data = data[size:]
	}
	payload, err := railsPayload(data, kind&0x80 != 0, limit)
	if err != nil {
		return ImportEntry{}, err
	}
	entry.Payload = payload
	return entry, nil
}

func railsExpiry(expiry float64) (time.Time, error) {
	if math.IsNaN(expiry) || expiry < 0 || expiry >= 253402300800 {
		return time.Time{}, ErrCorrupt
	}
	seconds, fraction := math.Modf(expiry)
	return time.Unix(int64(seconds), int64(fraction*1e9)).UTC(), nil
}

func railsPayload(data []byte, compressed bool, limit int) ([]byte, error) {
	if len(data) > limit {
		return nil, ErrTooLarge
	}
	if !compressed {
		return data, nil
	}
	payload, err := decompress(data, Zlib{}, limit)
	if err != nil && !errors.Is(err, ErrTooLarge) && !errors.Is(err, ErrCorrupt) {
		return nil, errors.Join(ErrCorrupt, err)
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
			return "", ErrCorrupt
		}
		return string(data), nil
	}
	r := marshalRecord{data: raw}
	value, err := r.literal(len(raw))
	if err != nil {
		return "", err
	}
	if len(r.data) != 0 {
		return "", ErrCorrupt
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
		return nil, ErrCorrupt
	}
	if !r.take(`"`) {
		return nil, ErrUnknownFormat
	}
	value, err := r.field(limit)
	if err != nil || !encoded {
		return value, err
	}
	const symbol = "\x06:\x06E"
	if bytes.HasPrefix([]byte(symbol), r.data) {
		return nil, ErrCorrupt
	}
	if !r.take(symbol) || !(r.take("T") || r.take("F")) {
		return nil, ErrUnknownFormat
	}
	return value, nil
}

// Check the canonical unsigned Marshal length before slicing or allocating.
func (r *marshalRecord) field(limit int) ([]byte, error) {
	raw := r.data
	if len(raw) == 0 {
		return nil, ErrCorrupt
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
			return nil, ErrCorrupt
		}
		raw = raw[tag:]
	default:
		return nil, ErrCorrupt
	}
	if uint64(size) > uint64(len(raw)) {
		return nil, ErrCorrupt
	}
	if int(size) > limit {
		return nil, ErrTooLarge
	}
	r.data = raw[size:]
	return raw[:size:size], nil
}
