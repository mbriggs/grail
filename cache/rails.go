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
// Ruby Marshal objects and serialized versions are unsupported.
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
		if bytes.HasPrefix(data[:size], []byte{4, 8}) {
			return ImportEntry{}, ErrUnknownFormat
		}
		if !utf8.Valid(data[:size]) {
			return ImportEntry{}, ErrCorrupt
		}
		version := string(data[:size])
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
