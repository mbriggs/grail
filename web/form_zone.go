package web

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/mbriggs/grail/params"
)

// WithZone returns a copy of the target whose timestamps are shown and read on the clocks
// of a zone. Call it in a controller's Form method, so that the page and the submission
// agree. The zone may depend on the reader.
//
// Go code still gets each moment in UTC. A time that the clocks skip is an error beside its
// field. A time that they repeat is shown with its offset, and typed without one it's an
// error that names both. A label that ends in " (UTC)" gets the zone's name instead. With
// nil, it's UTC again. This is for the fields of RecordForm. JSON and [Edit] stay in UTC.
func (f FormTarget) WithZone(zone *time.Location) FormTarget {
	f.zone = zone
	return f
}

// repeatedTime asks for an offset, so that field has to be a text input.
const repeatedTime = "repeated_time"

// problem is a value that the form refuses, with the message for its field.
type problem struct{ code, message string }

func (p problem) Error() string { return p.message }

func (f FormTarget) zoned() bool { return f.zone != nil && f.zone != time.UTC }

func (f FormTarget) zoneLabel(label string) string {
	text, utc := strings.CutSuffix(label, " (UTC)")
	if !utc || !f.zoned() {
		return label
	}
	if name := f.zone.String(); name != "" {
		text += " (" + name + ")"
	}
	return text
}

// clockText is what a control shows for a moment.
func (f FormTarget) clockText(at time.Time) string {
	if !f.zoned() {
		return at.UTC().Format(localTimestamp)
	}
	local := at.In(f.zone)
	if found := instants(local, f.zone); len(found) == 1 && found[0].Equal(at) && readable(local) {
		return local.Format(localTimestamp)
	}
	return offsetText(local)
}

func readable(at time.Time) bool { return at.Year() >= 1 && at.Year() <= 9999 }

// offsetText names one moment. The format has no seconds in an offset, as old ones had.
func offsetText(at time.Time) string {
	if _, offset := at.Zone(); offset%60 != 0 || !readable(at) {
		at = at.UTC()
	}
	return at.Format(time.RFC3339Nano)
}

// moment reads what somebody typed on the clocks of the zone, or with an offset.
func (f FormTarget) moment(raw []string) (time.Time, error) {
	at, err := params.Timestamp(raw)
	if !f.zoned() || len(raw) > 1 {
		return at, err
	}
	if err != nil {
		in := ""
		if name := f.zone.String(); name != "" {
			in = " in " + name
		}
		return at, problem{"invalid_timestamp", "Enter a date and time" + in + " (YYYY-MM-DDTHH:MM) or a timestamp with an offset."}
	}
	if clock := raw[0][len(time.DateOnly):]; strings.ContainsAny(clock, "Z+-") {
		return at, nil
	}
	found := instants(at, f.zone)
	switch len(found) {
	case 0:
		return time.Time{}, problem{"skipped_time", "The clocks skip this time. Choose another."}
	case 1:
		if !readable(found[0].UTC()) {
			return time.Time{}, problem{"invalid_timestamp", "Choose a time between the years 1 and 9999."}
		}
		return found[0].UTC(), nil
	}
	return time.Time{}, problem{repeatedTime, "The clocks show this time twice. Enter " + offsetText(found[0]) +
		" for the first or " + offsetText(found[len(found)-1]) + " for the second."}
}

// instants returns the moments when a zone's clocks show the date and time of at, in order.
// There are none in a gap and two in a repeated hour. It tries the offsets in use around
// that time, since ZoneBounds can misplace the end of a year. No known zone has kept an
// offset for less than an hour, or one of more than 26 hours.
func instants(at time.Time, zone *time.Location) []time.Time {
	clock := time.Date(at.Year(), at.Month(), at.Day(), at.Hour(), at.Minute(), at.Second(), at.Nanosecond(), time.UTC)
	var found []time.Time
	for hours := -26; hours <= 26; hours++ {
		_, offset := clock.Add(time.Duration(hours) * time.Hour).In(zone).Zone()
		moment := clock.Add(-time.Duration(offset) * time.Second).In(zone)
		if _, actual := moment.Zone(); actual == offset && !slices.ContainsFunc(found, moment.Equal) {
			found = append(found, moment)
		}
	}
	slices.SortFunc(found, time.Time.Compare)
	return found
}

// rejectParsed prefers the message of the value's own problem.
func (f *Field) rejectParsed(err error, count int) {
	if p, ok := errors.AsType[problem](err); ok {
		f.reject(p.code, p.message)
		return
	}
	f.rejectScalar(count)
}
