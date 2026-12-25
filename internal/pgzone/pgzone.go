// Package pgzone gives PostgreSQL sessions a time zone when the caller chose none.
package pgzone

import "strings"

// UTC sets the session's zone, so that now() stores UTC in a column without one. It
// leaves a zone that the connection already names. Don't add the zone to a URL instead:
// pg_dump and psql refuse one that sets it.
func UTC(params map[string]string) {
	for name, value := range params {
		if named(name, value) {
			return
		}
	}
	params["timezone"] = "UTC"
}

func named(name, value string) bool {
	return strings.EqualFold(name, "timezone") || name == "options" && strings.Contains(strings.ToLower(value), "timezone")
}
