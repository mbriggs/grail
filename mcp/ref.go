package mcp

import (
	"regexp"
	"strconv"
	"strings"
)

// Ref names a record as kind:key, as in order:4HD0.
func Ref(kind, key string) string { return kind + ":" + key }

// IDRef names a record by its ID.
func IDRef(kind string, id int64) string { return Ref(kind, strconv.FormatInt(id, 10)) }

// ParseID reads the ID in a ref's key.
func ParseID(key string) (int64, bool) {
	id, err := strconv.ParseInt(key, 10, 64)
	return id, err == nil && id > 0 && key == strconv.FormatInt(id, 10)
}

var refs = regexp.MustCompile(`\A([a-z_]+):([A-Za-z0-9#_.-]{1,64})\z`)

// maxRow is how many bytes of JSON one row of a list may take.
const maxRow = 300

// fit cuts the longest strings of a row until it is short enough, and says which it cut.
// A ref is never cut, since a part of one names nothing.
func fit(row map[string]any) map[string]any {
	most := maxRow
	for short := row; ; most = most * 3 / 4 {
		data, _ := encode(short) //nolint:errcheck // It came from JSON.
		if len(data) <= maxRow || most == 0 {
			return short
		}
		var cut []string
		short = map[string]any{}
		for _, name := range sortedKeys(row) {
			short[name] = row[name]
			text, ok := row[name].(string)
			if ok && name != "ref" && name != "state" && !refs.MatchString(text) && len(text) > most+len("…") {
				short[name], cut = strings.ToValidUTF8(text[:most], "")+"…", append(cut, name)
			}
		}
		if len(cut) > 0 {
			short["truncated"] = cut
		}
	}
}
