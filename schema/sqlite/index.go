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
	var terms []string
	var buf strings.Builder
	depth := 0
	closed := false
	for len(ddl) > 0 {
		token, n := indexToken(ddl)
		if n == 0 {
			return nil, ""
		}
		ddl = ddl[n:]
		switch token {
		case ";":
			if !closed || depth != 0 || !onlyTrivia(ddl) {
				return nil, ""
			}
			ddl = ""
			continue
		case "(":
			depth++
			if depth == 1 && !closed {
				buf.Reset()
				continue
			}
		case ",", ")":
			if depth == 1 && !closed {
				key := strings.Trim(buf.String(), sqlSpace)
				if key == "" {
					return nil, ""
				}
				terms = append(terms, key)
				buf.Reset()
				if token == ")" {
					closed = true
					depth = 0
				}
				continue
			}
			if token == ")" {
				depth--
				if depth < 0 {
					return nil, ""
				}
			}
		}
		buf.WriteString(token)
	}
	if !closed || depth != 0 {
		return nil, ""
	}
	tail := strings.Trim(buf.String(), sqlSpace)
	if tail == "" {
		return terms, ""
	}
	if len(tail) <= 5 || !strings.EqualFold(tail[:5], "where") || identifierByte(tail[5]) {
		return nil, ""
	}
	return terms, strings.TrimLeft(tail[5:], sqlSpace)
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
