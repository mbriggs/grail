package richtext

import "unicode/utf8"

// Truncate shortens plain text to at most limit Unicode code points,
// including the omission marker. It clips the marker if necessary.
// Use it on Content.Text before escaping, never on HTML.
func Truncate(text string, limit int, omission string) string {
	if limit <= 0 {
		return ""
	}
	if len(text) <= limit || len(prefixRunes(text, limit)) == len(text) {
		return text
	}
	omission = prefixRunes(omission, limit)
	return prefixRunes(text, limit-utf8.RuneCountInString(omission)) + omission
}

func prefixRunes(s string, n int) string {
	for i := range s {
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}
