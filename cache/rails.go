package cache

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"strconv"
	"time"
	"unicode/utf8"
)

// DecodeRailsString reads Active Support Cache::Coder string entries from
// trusted exports, after any Solid Cache decryption. The payload preserves
// original bytes and may alias data. The limit applies separately to the
// revision and payload. Rails 7.0 packs both together, so the zlib
// limit for that record is twice the field limit plus 64 framing bytes.
// Versions preserve string bytes, including binary revisions. Arbitrary
// Ruby Marshal objects and named encodings are unsupported.
func DecodeRailsString(data []byte, limit int) (ImportEntry, error) {
	if len(data) > 0 && (data[0] == 1 || bytes.HasPrefix(data, []byte("\x00\x04\x08"))) {
		return packedRailsString(data, limit)
	}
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

// Marshal70WithFallback writes Entry.pack, an array of one to three
// members with trailing nils removed. Only the middle slot can be nil.
func packedRailsString(data []byte, limit int) (ImportEntry, error) {
	if limit < 0 {
		return ImportEntry{}, ErrTooLarge
	}
	maxRecord := math.MaxInt
	if limit <= (math.MaxInt-64)/2 {
		maxRecord = 2*limit + 64
	}
	raw, err := railsPayload(data[1:], data[0] == 1, maxRecord)
	if err != nil {
		return ImportEntry{}, err
	}
	if len(raw) < 3 || !bytes.HasPrefix(raw, []byte("\x04\x08")) {
		return ImportEntry{}, ErrCorrupt
	}
	if raw[2] != '[' {
		return ImportEntry{}, ErrUnknownFormat
	}
	if len(raw) < 4 {
		return ImportEntry{}, ErrCorrupt
	}
	count := int(raw[3]) - 5
	if count < 1 || count > 3 {
		return ImportEntry{}, ErrUnknownFormat
	}
	return unpackRailsString(raw[4:], count, limit)
}

func unpackRailsString(data []byte, count, limit int) (ImportEntry, error) {
	r := marshalRecord{data: data}
	value, err := r.literal(limit)
	if err != nil {
		return ImportEntry{}, err
	}
	entry := ImportEntry{Payload: value}
	if count > 1 && !(count == 3 && r.take("0")) {
		entry.ExpiresAt, err = r.deadline()
		if err != nil {
			return ImportEntry{}, err
		}
	}
	if count == 3 {
		v, err := r.revision(value, limit)
		if err != nil {
			return ImportEntry{}, err
		}
		version := string(v)
		entry.Version = &version
	}
	if len(r.data) != 0 {
		return ImportEntry{}, ErrCorrupt
	}
	return entry, nil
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
	data         []byte
	seenEncoding bool
}

func (r *marshalRecord) take(prefix string) bool {
	rest, ok := bytes.CutPrefix(r.data, []byte(prefix))
	r.data = rest
	return ok
}

// Marshal assigns index zero to the array and one to its value. The
// revision may reuse that string. No other object graph is supported.
func (r *marshalRecord) revision(value []byte, limit int) ([]byte, error) {
	if r.take("@") {
		if !r.take("\x06") {
			return nil, ErrCorrupt
		}
		return value, nil
	}
	return r.literal(limit)
}

func (r *marshalRecord) deadline() (time.Time, error) {
	if len(r.data) == 0 {
		return time.Time{}, ErrCorrupt
	}
	if !r.take("f") {
		return time.Time{}, ErrUnknownFormat
	}
	raw, err := r.field(32)
	if err != nil {
		return time.Time{}, ErrCorrupt
	}
	if len(bytes.Trim(raw, "0123456789.e+-")) != 0 {
		return time.Time{}, ErrCorrupt
	}
	expiry, err := strconv.ParseFloat(string(raw), 64)
	if err != nil {
		return time.Time{}, ErrCorrupt
	}
	return railsExpiry(expiry)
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
	// Ruby interns the :E encoding symbol. Its only possible index
	// in this restricted grammar is zero on the second encoded string.
	symbol := "\x06:\x06E"
	if r.seenEncoding {
		symbol = "\x06;\x00"
	}
	if bytes.HasPrefix([]byte(symbol), r.data) {
		return nil, ErrCorrupt
	}
	if !r.take(symbol) || !(r.take("T") || r.take("F")) {
		return nil, ErrUnknownFormat
	}
	r.seenEncoding = true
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
