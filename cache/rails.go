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
// revision and payload, both before and after standard zlib decompression.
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
	var entry ImportEntry
	// The last supported calendar year is 9999. Only -1 means no deadline.
	expiry := math.Float64frombits(binary.LittleEndian.Uint64(data[3:]))
	if math.IsNaN(expiry) || math.IsInf(expiry, 0) || expiry >= 253402300800 || (expiry < 0 && expiry != -1) {
		return ImportEntry{}, ErrCorrupt
	}
	if expiry >= 0 {
		seconds, fraction := math.Modf(expiry)
		entry.ExpiresAt = time.Unix(int64(seconds), int64(fraction*1e9)).UTC()
	}
	size := int(int32(binary.LittleEndian.Uint32(data[11:])))
	data = data[15:]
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
	if len(data) > limit {
		return ImportEntry{}, ErrTooLarge
	}
	if kind&0x80 != 0 {
		var err error
		data, err = decompress(data, Zlib{}, limit)
		if err != nil {
			if errors.Is(err, ErrTooLarge) || errors.Is(err, ErrCorrupt) {
				return ImportEntry{}, err
			}
			return ImportEntry{}, errors.Join(ErrCorrupt, err)
		}
	}
	entry.Payload = data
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
	raw, encoded := bytes.CutPrefix(raw, []byte("I"))
	raw, literal := bytes.CutPrefix(raw, []byte{'"'})
	if !literal {
		return "", ErrUnknownFormat
	}
	if encoded {
		// One instance variable, :E, set to true (UTF-8) or false (US-ASCII).
		var ok bool
		raw, ok = bytes.CutSuffix(raw, []byte("\x06:\x06ET"))
		if !ok {
			raw, ok = bytes.CutSuffix(raw, []byte("\x06:\x06EF"))
			if !ok {
				return "", ErrUnknownFormat
			}
		}
	}
	return literalVersion(raw)
}

// The outer header already bounded the record. Check the canonical
// nonnegative Marshal length against the available bytes without allocating.
func literalVersion(raw []byte) (string, error) {
	if len(raw) == 0 {
		return "", ErrCorrupt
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
			return "", ErrCorrupt
		}
		raw = raw[tag:]
	default:
		return "", ErrCorrupt
	}
	if int(size) != len(raw) {
		return "", ErrCorrupt
	}
	return string(raw), nil
}
