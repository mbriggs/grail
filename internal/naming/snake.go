// Package naming shares file and resource conventions between generation and dispatch.
package naming

import (
	"regexp"
	"strings"
)

var (
	word    = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	acronym = regexp.MustCompile(`([A-Z]+)([A-Z][a-z])`)
)

func Snake(s string) string {
	return strings.ToLower(word.ReplaceAllString(acronym.ReplaceAllString(s, "${1}_$2"), "${1}_$2"))
}
