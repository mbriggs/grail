package cache

import (
	"github.com/mbriggs/grail/internal/assert"

	"crypto/md5" // #nosec G501 -- Solid Cache uses MD5 to place keys on shards.
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash/crc32"
)

// Match SolidCache::MaglevHash. A prime size means every nonzero stride
// traverses every slot. Generate each permutation lazily.
const tableSize = 2053

type maglev [tableSize]uint16

func permutationSeed(value string) uint32 {
	digest := md5.Sum([]byte(value)) // #nosec G401 -- Must reproduce Solid Cache's shard positions.
	return binary.BigEndian.Uint32(digest[:])
}

// Names must be sorted, unique and nonempty.
func newMaglev(names []string) maglev {
	type permutation struct{ slot, step int }
	prefs := make([]permutation, len(names))
	for i, name := range names {
		prefs[i] = permutation{
			int(permutationSeed(name+"offset") % tableSize),
			1 + int(permutationSeed(name+"skip")%(tableSize-1)),
		}
	}
	var slots maglev
	var used [tableSize]bool
	var node uint16
	for range slots {
		p := &prefs[node]
		for tries := 0; tries < tableSize && used[p.slot]; tries++ {
			p.slot = (p.slot + p.step) % tableSize
		}
		assert.That(!used[p.slot], "maglev exhausted a permutation with a free slot")
		slots[p.slot] = node
		used[p.slot] = true
		node++
		if int(node) == len(names) {
			node = 0
		}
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
