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
	for i := range len(target) {
		c := target[i]
		if c <= ' ' || c >= 127 || strings.ContainsRune("\"<>`", rune(c)) {
			return false
		}
	}
	decoded, err := url.PathUnescape(target)
	if err != nil || !utf8.ValidString(decoded) || strings.Contains(target, `\`) || strings.IndexFunc(decoded, unicode.IsControl) >= 0 {
		return false
	}
	path, _, _ := strings.Cut(target, "?")
	path, _, _ = strings.Cut(path, "#")
	path, _ = url.PathUnescape(path)
	for segment := range strings.SplitSeq(path, "/") {
		if segment == "." || segment == ".." {
			return false
		}
	}
	return !strings.HasPrefix(path, "//") && !strings.Contains(path, `\`)
}
