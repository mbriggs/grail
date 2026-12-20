package sqlite

import (
	"strings"

	"github.com/mbriggs/grail/schema"
)

// index_xinfo identifies columns and their collations. SQLite only retains
// expression text and partial predicates in sqlite_schema.sql.
func indexTarget(idx *schema.Index) {
	if len(idx.Columns) == 0 || len(idx.Columns) != len(idx.Collations) {
		return
	}
	var terms []string
	if idx.Definition != "" {
		var predicate string
		terms, predicate = indexTerms(idx.Definition)
		if len(terms) != len(idx.Columns) || idx.Partial != (predicate != "") {
			return
		}
		idx.Keys, idx.Predicate = terms, predicate
	}
	if !idx.Unique {
		return
	}
	keys := make([]string, len(idx.Columns))
	quote := func(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
	for i, name := range idx.Columns {
		if name == "" {
			if terms == nil {
				return
			}
			keys[i] = terms[i]
		} else {
			// Preserve the index's comparison, including a COLLATE override of
			// the column declaration. Sort direction does not affect equality.
			keys[i] = quote(name) + " COLLATE " + quote(idx.Collations[i])
		}
	}
	idx.ConflictTarget = "(" + strings.Join(keys, ", ") + ")"
	if idx.Partial {
		idx.ConflictTarget += " WHERE " + idx.Predicate
	}
}

// SQLite permits non-ASCII bytes in unquoted identifiers. Trimming Unicode
// whitespace can retarget an upsert to another column or partial index.
const sqlSpace = " \t\r\n\f"

// Keep quoted text verbatim. Replace comments with separators so a final
// line comment cannot consume the following DO UPDATE clause.
func indexToken(s string) (string, int) {
	switch {
	case strings.HasPrefix(s, "--"):
		n := strings.IndexByte(s, '\n')
		if n < 0 {
			n = len(s)
		}
		return " ", n
	case strings.HasPrefix(s, "/*"):
		n := strings.Index(s[2:], "*/")
		if n < 0 {
			return "", 0
		}
		return " ", n + 4
	case s[0] == '\'' || s[0] == '"' || s[0] == '`' || s[0] == '[':
		n := quotedEnd(s)
		return s[:n], n
	default:
		return s[:1], 1
	}
}

// Split a catalog CREATE INDEX at the outer list delimiters.
func indexTerms(ddl string) ([]string, string) {
	var state indexList
	for len(ddl) > 0 {
		token, n := indexToken(ddl)
		if n == 0 {
			return nil, ""
		}
		ddl = ddl[n:]
		if token == ";" {
			if !onlyTrivia(ddl) {
				return nil, ""
			}
			break
		}
		if !state.consume(token) {
			return nil, ""
		}
	}
	if !state.closed || state.depth != 0 {
		return nil, ""
	}
	return state.result()
}

type indexList struct {
	terms  []string
	buf    strings.Builder
	depth  int
	closed bool
}

func (state *indexList) consume(token string) bool {
	switch token {
	case "(":
		state.depth++
		if state.depth == 1 && !state.closed {
			state.buf.Reset()
			return true
		}
	case ",", ")":
		if state.depth == 1 && !state.closed {
			key := strings.Trim(state.buf.String(), sqlSpace)
			if key == "" {
				return false
			}
			state.terms = append(state.terms, key)
			state.buf.Reset()
			if token == ")" {
				state.closed = true
				state.depth = 0
			}
			return true
		}
		if token == ")" {
			state.depth--
			if state.depth < 0 {
				return false
			}
		}
	}
	state.buf.WriteString(token)
	return true
}

func (state *indexList) result() ([]string, string) {
	tail := strings.Trim(state.buf.String(), sqlSpace)
	if tail == "" {
		return state.terms, ""
	}
	if len(tail) <= 5 || !strings.EqualFold(tail[:5], "where") || identifierByte(tail[5]) {
		return nil, ""
	}
	return state.terms, strings.TrimLeft(tail[5:], sqlSpace)
}

func onlyTrivia(s string) bool {
	for len(s) > 0 {
		token, n := indexToken(s)
		if n == 0 || strings.Trim(token, sqlSpace) != "" {
			return false
		}
		s = s[n:]
	}
	return true
}

func identifierByte(ch byte) bool {
	return ch >= 0x80 || ch == '_' || ch == '$' || ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9'
}

func quotedEnd(ddl string) int {
	end := ddl[0]
	if end == '[' {
		end = ']'
	}
	for i := 1; i < len(ddl); i++ {
		if ddl[i] != end {
			continue
		}
		if end != ']' && i+1 < len(ddl) && ddl[i+1] == end {
			i++
			continue
		}
		return i + 1
	}
	return 0
}
