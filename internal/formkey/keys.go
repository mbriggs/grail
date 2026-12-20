// Package formkey identifies ambiguous inputs shared by flat form binders.
package formkey

import (
	"regexp"
	"slices"
	"strings"
)

// Rails groups keys like date(1i) under date. Flat forms cannot assign a
// component or a nested value. Collect their names so callers report errors
// in selection order and ignore fields outside the allowlist.
var component = regexp.MustCompile(`\([0-9]+[if]?\)$`)

// Alternates adds fields with nested, suffixed or component keys to bad.
func Alternates[V any](root string, parts map[string]V, bad map[string]bool, allowed ...string) map[string]bool {
	for key := range parts {
		raw, ok := strings.CutPrefix(key, root+"[")
		if !ok {
			continue
		}
		name, rest, closed := strings.Cut(raw, "]")
		if !closed || rest == "" && !strings.HasSuffix(name, ")") {
			continue
		}
		base := component.ReplaceAllString(name, "")
		if rest != "" || name != base {
			if !slices.Contains(allowed, base) {
				continue
			}
			if bad == nil {
				bad = make(map[string]bool)
			}
			bad[base] = true
		}
	}
	return bad
}
