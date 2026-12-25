// Package localpath checks root-relative links shared by redirects and rich text.
package localpath

import (
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

func Valid(target string) bool {
	if !strings.HasPrefix(target, "/") || strings.HasPrefix(target, "//") {
		return false
	}
	if _, err := url.PathUnescape(target); err != nil || strings.ContainsFunc(target, unsafe) {
		return false
	}
	rest, fragment, _ := strings.Cut(target, "#")
	path, _, _ := strings.Cut(rest, "?")
	// A query can hold anything that a visitor typed, and stays escaped.
	decoded, err := url.PathUnescape(path + fragment)
	if err != nil || !utf8.ValidString(decoded) || strings.IndexFunc(decoded, unicode.IsControl) >= 0 {
		return false
	}
	path, _ = url.PathUnescape(path)
	for segment := range strings.SplitSeq(path, "/") {
		if segment == "." || segment == ".." {
			return false
		}
	}
	return !strings.HasPrefix(path, "//") && !strings.Contains(path, `\`)
}

// unsafe reports a character that a URL must escape, or that browsers read as a slash.
func unsafe(r rune) bool { return r <= ' ' || r >= 127 || strings.ContainsRune("\"<>`\\", r) }
