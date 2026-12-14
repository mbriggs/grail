package sqlrow

import "time"

// ParseTimestamp recognizes literal dates and timestamps shared by SQLite
// scans and catalog defaults. Driver-specific encodings stay in the adapter.
func ParseTimestamp(value string) (time.Time, bool) {
	for _, layout := range []string{time.DateTime, time.DateOnly, time.RFC3339Nano,
		"2006-01-02 15:04:05Z07:00", "2006-01-02T15:04:05", "2006-01-02 15:04", "2006-01-02T15:04"} {
		if t, err := time.Parse(layout, value); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}
