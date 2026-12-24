package controllertest

import (
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

var fingerprint = regexp.MustCompile(`(/assets/[^"\s]*)-[0-9a-f]{64}(\.\w+)`)

// Unversioned replaces fingerprinted asset URLs with the file's own name.
func Unversioned(body string) string { return fingerprint.ReplaceAllString(body, "$1$2") }

// HasTag reports whether body has an element with all these attributes, given as
// names and values, in any order.
func HasTag(body, name string, attributes ...string) bool {
	z := html.NewTokenizer(strings.NewReader(Unversioned(body)))
	for kind := z.Next(); kind != html.ErrorToken; kind = z.Next() {
		if token := z.Token(); (kind == html.StartTagToken || kind == html.SelfClosingTagToken) && token.Data == name && matches(token, attributes) {
			return true
		}
	}
	return false
}

func matches(token html.Token, attributes []string) bool {
	values := make(map[string]string, len(token.Attr))
	for _, a := range token.Attr {
		values[a.Key] = a.Val
	}
	for i := 0; i+1 < len(attributes); i += 2 {
		if value, ok := values[attributes[i]]; !ok || value != attributes[i+1] {
			return false
		}
	}
	return true
}
