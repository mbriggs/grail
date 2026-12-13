package sqlite

import (
	"strings"

	"grail/schema"
)

// index_xinfo identifies columns and their collations. SQLite only retains
// expression text and partial predicates in sqlite_schema.sql.
func indexTarget(idx *schema.Index) {
	if len(idx.Columns) == 0 || len(idx.Columns) != len(idx.Collations) {
		return
	}
	var terms []string
	if idx.Definition != "" {
		terms, idx.Predicate = indexTerms(idx.Definition)
		if len(terms) != len(idx.Columns) || idx.Partial != (idx.Predicate != "") {
			return
		}
		idx.Keys = terms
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

// Split a catalog CREATE INDEX at the outer list delimiters. Keep quoted
// text verbatim. Strip comments so a trailing line comment cannot consume
// the following DO UPDATE clause.
func indexTerms(ddl string) ([]string, string) {
	var terms []string
	var buf strings.Builder
	depth := 0
	closed := false
	for i := 0; i < len(ddl); {
		ch := ddl[i]
		switch {
		case ch == '\'' || ch == '"' || ch == '`' || ch == '[':
			end, ok := quotedEnd(ddl, i)
			if !ok {
				return nil, ""
			}
			buf.WriteString(ddl[i:end])
			i = end
		case strings.HasPrefix(ddl[i:], "--"):
			n := strings.IndexByte(ddl[i:], '\n')
			if n < 0 {
				i = len(ddl)
			} else {
				i += n
			}
			buf.WriteByte(' ')
		case strings.HasPrefix(ddl[i:], "/*"):
			n := strings.Index(ddl[i+2:], "*/")
			if n < 0 {
				return nil, ""
			}
			i += n + 4
			buf.WriteByte(' ')
		case ch == ';':
			if strings.TrimSpace(ddl[i+1:]) != "" {
				return nil, ""
			}
			i++
		case !closed && ch == '(' && depth == 0:
			depth = 1
			buf.Reset()
			i++
		case !closed && depth == 1 && (ch == ',' || ch == ')'):
			key := strings.TrimSpace(buf.String())
			if key == "" {
				return nil, ""
			}
			terms = append(terms, key)
			buf.Reset()
			if ch == ')' {
				depth = 0
				closed = true
			}
			i++
		default:
			if ch == '(' {
				depth++
			}
			if ch == ')' {
				depth--
				if depth < 0 {
					return nil, ""
				}
			}
			buf.WriteByte(ch)
			i++
		}
	}
	if !closed || depth != 0 {
		return nil, ""
	}
	tail := strings.TrimSpace(buf.String())
	if tail == "" {
		return terms, ""
	}
	if len(tail) <= 5 || !strings.EqualFold(tail[:5], "where") {
		return nil, ""
	}
	return terms, strings.TrimSpace(tail[5:])
}

func quotedEnd(ddl string, i int) (int, bool) {
	end := ddl[i]
	if end == '[' {
		end = ']'
	}
	for i++; i < len(ddl); i++ {
		if ddl[i] != end {
			continue
		}
		if end != ']' && i+1 < len(ddl) && ddl[i+1] == end {
			i++
			continue
		}
		return i + 1, true
	}
	return 0, false
}
