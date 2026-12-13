package cache

import (
	"crypto/md5"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash/crc32"
)

// Match SolidCache::MaglevHash. A prime size means every nonzero stride
// traverses every slot. Generate each permutation lazily.
const tableSize = 2053

type maglev [tableSize]uint16

// Names must be sorted, unique and nonempty.
func newMaglev(names []string) maglev {
	type permutation struct{ slot, step int }
	prefs := make([]permutation, len(names))
	for i, name := range names {
		// The first four MD5 bytes select a permutation, not a security token.
		offset := md5.Sum([]byte(name + "offset"))
		skip := md5.Sum([]byte(name + "skip"))
		prefs[i] = permutation{
			int(binary.BigEndian.Uint32(offset[:]) % tableSize),
			1 + int(binary.BigEndian.Uint32(skip[:])%(tableSize-1)),
		}
	}
	var slots maglev
	var used [tableSize]bool
	for i := range slots {
		node := i % len(names)
		p := &prefs[node]
		for used[p.slot] {
			p.slot = (p.slot + p.step) % tableSize
		}
		slots[p.slot] = uint16(node)
		used[p.slot] = true
	}
	return slots
}

// Normalize only for routing. The selected store keeps its own binary key
// encoding. Solid Cache defaults to 1024 bytes and Rails 7+ applications
// use the first 32 hexadecimal characters of a SHA-256 digest.
func (m *maglev) index(prefix, key string) int {
	normalized := prefix + key
	if len(normalized) > 1024 {
		digest := sha256.Sum256([]byte(normalized))
		const marker = ":hash:"
		normalized = normalized[:1024-len(marker)-32] + marker + hex.EncodeToString(digest[:16])
	}
	return int(m[crc32.ChecksumIEEE([]byte(normalized))%tableSize])
}
