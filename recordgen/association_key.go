package recordgen

import (
	"slices"
	"strings"

	"github.com/mbriggs/grail/schema"
)

// A reverse association needs a unique subset of the foreign key. Link
// writes need exactly the pair of endpoints, so neither can be lost.
func associationKey(child schema.Table, refs ...association) bool {
	comparisons := map[string]string{}
	width := 0
	for _, ref := range refs {
		width += len(ref.local)
		for i, name := range ref.local {
			if child.Engine == schema.SQLite {
				if collation := sqliteComparison(child, name, ref.target, ref.remote, i); collation != "" {
					comparisons[name] = collation
				}
			} else {
				comparisons[name] = ""
			}
		}
	}
	for _, idx := range associationIndexes(child) {
		if len(refs) == 2 && len(idx.Columns) != width {
			continue
		}
		if matchesComparison(idx, comparisons) {
			return true
		}
	}
	return false
}

func matchesComparison(idx schema.Index, wanted map[string]string) bool {
	seen := map[string]bool{}
	for i, name := range idx.Columns {
		collation, ok := wanted[name]
		if !ok || seen[name] {
			return false
		}
		seen[name] = true
		if collation != "" && (i >= len(idx.Collations) || !strings.EqualFold(collation, idx.Collations[i])) {
			return false
		}
	}
	return true
}

func associationIndexes(t schema.Table) []schema.Index {
	var indexes []schema.Index
	primary := false
	for _, idx := range t.Indexes {
		primary = primary || idx.Primary
		if !associationIndex(idx) {
			continue
		}
		if idx.Columns == nil {
			idx.Columns = idx.Keys
		}
		if len(idx.Columns) > 0 && !slices.Contains(idx.Columns, "") {
			indexes = append(indexes, idx)
		}
	}
	// SQLite rowid aliases have no separate primary index.
	if !primary && len(t.PrimaryKey) > 0 {
		idx := schema.Index{Columns: t.PrimaryKey}
		if t.Engine == schema.SQLite {
			idx.Collations = []string{"BINARY"}
		}
		indexes = append(indexes, idx)
	}
	return indexes
}

// SQLite applies the parent's affinity and collation to a foreign key.
// A valid reference has a unique parent index with the declared comparison.
// If candidate indexes disagree, the catalog cannot prove which is declared.
func sqliteComparison(child schema.Table, name string, parent schema.Table, keys []string, pos int) string {
	kind := sqliteKeyType(child, name)
	if pos >= len(keys) || kind == "" || kind != sqliteKeyType(parent, keys[pos]) {
		return ""
	}
	var result string
	for _, idx := range associationIndexes(parent) {
		if len(idx.Columns) != len(keys) || !sameColumns(idx.Columns, keys) {
			continue
		}
		n := slices.Index(idx.Columns, keys[pos])
		if n < 0 || n >= len(idx.Collations) {
			return ""
		}
		collation := idx.Collations[n]
		if result != "" && !strings.EqualFold(result, collation) {
			return ""
		}
		result = collation
	}
	return result
}

func sameColumns(a, b []string) bool {
	for _, key := range b {
		if !slices.Contains(a, key) {
			return false
		}
	}
	return true
}

// Require matching storage conversions. A TEXT unique index, for example,
// distinguishes "01" from "1" even when an INTEGER parent equates them.
func sqliteKeyType(t schema.Table, name string) string {
	for _, c := range t.Columns {
		if c.Name != name {
			continue
		}
		if c.Type == "" || (c.Type == "ANY" && t.Strict) {
			return "[]byte"
		}
		return sqliteType(c)
	}
	return ""
}

func associationIndex(idx schema.Index) bool {
	return idx.Valid && idx.Unique && !idx.Partial && idx.Predicate == "" && !idx.Deferrable && !idx.NonstandardEquality
}
