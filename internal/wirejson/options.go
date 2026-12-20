// Package wirejson defines the JSON representation of stored values.
package wirejson

import (
	jsonopts "encoding/json"
	"encoding/json/v2"
)

// Stored keeps map order deterministic and preserves null collections.
// Queue delays use integer nanoseconds, including nested duration fields.
func Stored() json.Options { return stored }

var stored = json.JoinOptions(
	json.Deterministic(true),
	json.FormatNilMapAsNull(true),
	json.FormatNilSliceAsNull(true),
	jsonopts.FormatDurationAsNano(true),
)
