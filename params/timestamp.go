package params

import (
	"bytes"
	"encoding/json/v2"
	"regexp"
	"strings"
	"time"

	"github.com/mbriggs/grail/internal/formvalue"
)

// A datetime-local input can omit seconds. Require an explicit T and
// limit fractions before time.Parse can silently truncate them.
var timestampText = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}(:[0-9]{2}(\.[0-9]{1,9})?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])?)?$`)

// Timestamp accepts one HTML datetime-local value in UTC or one RFC 3339
// timestamp with an offset. The result is always in UTC.
func Timestamp(values []string) (time.Time, error) {
	if len(values) != 1 || !timestampText.MatchString(values[0]) {
		return time.Time{}, errInvalidScalar
	}
	text := values[0]
	if len(text) == len("2006-01-02T15:04") {
		text += ":00"
	}
	if !strings.ContainsAny(text[len("2006-01-02T15:04:05"):], "Z+-") {
		text += "Z"
	}
	t, err := time.Parse(time.RFC3339Nano, text)
	if err != nil || t.Year() < 1 || t.UTC().Year() < 1 || t.UTC().Year() > 9999 {
		return time.Time{}, errInvalidScalar
	}
	return t.UTC(), nil
}

func setTimestamp(dst any, v value) error {
	if len(v.files) != 0 {
		return errInvalidScalar
	}
	p, nullable := dst.(**time.Time)
	if nullable && (v.json && bytes.Equal(bytes.TrimSpace(v.raw), []byte("null")) || formvalue.Blank(v.form)) {
		*p = nil
		return nil
	}
	if v.json {
		var text string
		if json.Unmarshal(v.raw, &text) != nil {
			return errInvalidScalar
		}
		v.form = []string{text}
	}
	t, err := Timestamp(v.form)
	if err != nil {
		return err
	}
	if nullable {
		*p = &t
	} else {
		*dst.(*time.Time) = t
	}
	return nil
}
