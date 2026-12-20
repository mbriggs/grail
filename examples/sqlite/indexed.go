package sqlite

import (
	"maps"
	"net/url"
	"slices"
	"strings"

	record "github.com/mbriggs/grail/record/core"
)

// A scope is a full field prefix, never a record ID or a slice offset.
// Count submitted rows before ignoring blank additions or deletions.
type scopeSet map[string]scopeSet

func (rows scopeSet) add(key, tail string, limit int) (scope, field string, err error) {
	digits, field, ok := strings.Cut(tail, "]")
	digits, bracket := strings.CutPrefix(digits, "[")
	if !ok || !bracket || digits == "" || len(digits) > 1 && digits[0] == '0' {
		return "", "", record.ErrStale
	}
	for _, d := range digits {
		if d < '0' || d > '9' {
			return "", "", record.ErrStale
		}
	}
	scope = key[:len(key)-len(field)]
	if _, found := rows[scope]; !found {
		if len(rows) >= limit {
			return "", "", record.ErrStale
		}
		rows[scope] = nil
	}
	return scope, field, nil
}

func (rows scopeSet) ordered() []string {
	return slices.SortedFunc(maps.Keys(rows), func(a, b string) int {
		if len(a) != len(b) {
			return len(a) - len(b)
		}
		return strings.Compare(a, b)
	})
}

func packScopes(v url.Values) (scopeSet, error) {
	packs := scopeSet{}
	for key := range v {
		tail, ok := strings.CutPrefix(key, packScope)
		if !ok {
			continue
		}
		pack, field, err := packs.add(key, tail, maxPacks)
		if err != nil {
			return nil, err
		}
		switch field {
		case "[id]", "[label]", "[units]", "[_destroy]":
			continue
		}
		tail, ok = strings.CutPrefix(field, "[barcodes_attributes]")
		if !ok {
			return nil, record.ErrStale
		}
		if packs[pack] == nil {
			packs[pack] = scopeSet{}
		}
		_, field, err = packs[pack].add(key, tail, maxBarcodes)
		if err != nil || !slices.Contains([]string{"[id]", "[code]", "[_destroy]"}, field) {
			return nil, record.ErrStale
		}
	}
	return packs, nil
}
