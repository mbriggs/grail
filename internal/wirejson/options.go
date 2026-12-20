// Package wirejson defines the JSON options for data that survives an upgrade.
package wirejson

import "encoding/json"

// Stored preserves the original bytes for signed values, cached objects and
// queued arguments. In particular, a nil list stays null, maps are sorted,
// and durations are numbers of nanoseconds. Use v2 defaults for new input.
func Stored() json.Options { return json.DefaultOptionsV1() }
