package cache

import (
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/mbriggs/grail/record/sqlite"
)

// From ../solid_cache/lib/solid_cache/maglev_hash.rb. For each node set hash
// lookup.pack("n*") and (0...10_000).map { |i| hash.node("prefix:#{i}") }.join("\0").
func TestSolidCacheRouting(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ nodes, lookup, keys string }{
		{"node1 node2", "cbbedf5ad3f9dae8ad310008445433811b25c55be18fcb6450bb9d4a17ebca69", "f513fb1d29d3c56920b7160039c7cc06da22afd817198e4a6190e5de7acd5e13"},
		{"node3 node1 node2", "af8f28703c9e70163a7376111a17eb24d3a85c782ee725e2a7932d020260e8a3", "5588edd45c3d94e3a30aa0640887ab6c8ad06cf402d108125dfab0e5e174c161"},
		{"node1 node3 node4 node2", "5b740b530a444844e00537485fdfe11c85b947d99e3b6edb04d3b69f4d955b39", "f655b877de521e67c8a815dfab4015e4e03911313ab8e9f39d7ca747c702c396"},
		{"node1 node2 node3 node4 node5", "96bbf419dec8154269ac2335872b12dd5b83f6ead95f031a05b7b9354452b881", "d13c50cd94d036b9f10da5bd7ef23a55169d7e9cf1a2b1976f102bafc0a687e6"},
		{"zulu alpha café", "ab9be5ba5a27720008e297cae1b8edcb757fd218e0838a52a52b72356a030c73", "bdd60eb9fa3b12e37c30dad46d23caa6b58e2a2c11c7d00887bb8b0562cc44ba"},
	} {
		nodes := map[string]Store{}
		for _, name := range strings.Fields(tc.nodes) {
			nodes[name] = Store{DB: sqlite.Wrap(new(sql.DB)), Namespace: "prefix"}
		}
		s, err := NewSharded(nodes)
		if err != nil {
			t.Fatal(err)
		}
		clear(nodes)
		var packed []byte
		for _, n := range s.shards.slots {
			packed = binary.BigEndian.AppendUint16(packed, n)
		}
		if fmt.Sprintf("%x", sha256.Sum256(packed)) != tc.lookup {
			t.Fatal(tc.nodes, "permutation mismatch")
		}
		keys := make([]string, 10_000)
		for i := range keys {
			keys[i] = s.ShardFor(strconv.Itoa(i))
		}
		if fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(keys, "\x00")))) != tc.keys {
			t.Fatal(tc.nodes, "routing mismatch")
		}
	}
}

func TestShardConfiguration(t *testing.T) {
	t.Parallel()
	db := Store{DB: sqlite.Wrap(new(sql.DB))}
	for _, nodes := range []map[string]Store{nil, {"": db}, {"a": {}}, {"a": db.WithVersion("")}, {"a": db, "b": {DB: sqlite.Wrap(new(sql.DB)), Namespace: "other"}}} {
		if _, err := NewSharded(nodes); err == nil {
			t.Fatal("accepted", nodes)
		}
	}
	nodes := map[string]Store{"0": db}
	one, err := NewSharded(nodes)
	if err != nil || one.ShardFor("k") != "0" {
		t.Fatal(err)
	}
	for i := 1; i < tableSize; i++ {
		nodes[strconv.Itoa(i)] = Store{DB: sqlite.Wrap(new(sql.DB))}
	}
	s, err := NewSharded(nodes)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[uint16]bool{}
	for _, slot := range s.shards.slots {
		seen[slot] = true
	}
	if len(seen) != tableSize {
		t.Fatal(len(seen))
	}
	nodes["extra"] = db
	if _, err := NewSharded(nodes); err == nil {
		t.Fatal("too many nodes accepted")
	}
}

// From Solid Cache's dummy app with config/cache_shards.yml. Hash the
// shard names after normalizing each key through the store's normalize_key.
func TestSolidCacheLongKeyRouting(t *testing.T) {
	t.Parallel()
	stores := make(map[string]Store)
	for _, name := range []string{"primary_shard_one", "primary_shard_two", "secondary_shard_one", "secondary_shard_two"} {
		stores[name] = Store{DB: sqlite.Wrap(new(sql.DB)), Namespace: "prefix"}
	}
	s, err := NewSharded(stores)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for i := 1010; i <= 1060; i++ {
		names = append(names, s.ShardFor(strings.Repeat("x", i)))
	}
	if got := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(names, "\x00")))); got != "126430898b828524d3360d6059974c9eaee8a3268408414c54d345cf4b52a85c" {
		t.Fatal(got)
	}
}
