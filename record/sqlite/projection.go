package sqlite

import (
	"database/sql"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/mbriggs/grail/internal/sqlrow"
)

// A driver may return text for datetime(6) or for an expression such
// as MAX. Use the same conversion for full records and projections.
// Single-pointer scanners fit directly in the destination interfaces.
func scanDestinations(dest []any) []any {
	for i, d := range dest {
		switch v := d.(type) {
		case *[]byte:
			dest[i] = blobScan[[]byte]{v}
		case **[]byte:
			dest[i] = blobScan[*[]byte]{v}
		case *any:
			dest[i] = blobScan[any]{v}
		case **any:
			dest[i] = blobScan[*any]{v}
		case *time.Time:
			if v != nil {
				dest[i] = (*timestamp)(v)
			}
		case **time.Time:
			if v != nil {
				dest[i] = optionalTimestamp{v}
			}
		}
	}
	return dest
}

// Some drivers report an empty BLOB as []byte(nil). Only an untyped nil
// represents SQL NULL. Normalize before database/sql copies the bytes so
// binding the result again preserves the original storage class.
type blobScan[T any] struct{ dst *T }

func (d blobScan[T]) Scan(src any) error {
	if d.dst == nil {
		return fmt.Errorf("sqlite: nil scan destination")
	}
	if b, ok := src.([]byte); ok && b == nil {
		src = []byte{}
	}
	var dest sql.Null[T]
	if err := dest.Scan(src); err != nil {
		return err
	}
	*d.dst = dest.V
	return nil
}

type optionalTimestamp struct{ dst **time.Time }

func (d optionalTimestamp) Scan(src any) error {
	if src == nil {
		*d.dst = nil
		return nil
	}
	var t timestamp
	if err := t.Scan(src); err != nil {
		return err
	}
	*d.dst = (*time.Time)(&t)
	return nil
}

type timestamp time.Time

func (d *timestamp) Scan(src any) error {
	if b, ok := src.([]byte); ok {
		src = string(b)
	}
	var t time.Time
	switch v := src.(type) {
	case time.Time:
		t = v
	case string:
		var err error
		t, err = parseTimestamp(v)
		if err != nil {
			return fmt.Errorf("sqlite: invalid date or timestamp %q", v)
		}
	default:
		return fmt.Errorf("sqlite: cannot scan %T into time.Time", src)
	}
	*d = timestamp(t)
	return nil
}

// modernc's default binding is time.Time.String. Its optional monotonic
// reading has meaning only in the original process. Accept that suffix
// solely on Go's zoned format, never on ordinary SQL dates or timestamps.
var monotonicReading = regexp.MustCompile(`^[+-][0-9]{1,10}\.[0-9]{9}$`)

func parseTimestamp(value string) (time.Time, error) {
	if t, ok := sqlrow.ParseTimestamp(value); ok {
		return t, nil
	}
	if wall, reading, ok := strings.Cut(value, " m="); ok && monotonicReading.MatchString(reading) {
		value = wall
	}
	// Go repeats the offset when the zone has no name.
	if i := strings.LastIndexByte(value, ' '); i >= 0 && strings.HasSuffix(value[:i], value[i:]) {
		return time.Parse("2006-01-02 15:04:05 -0700", value[:i])
	}
	return time.Parse("2006-01-02 15:04:05 -0700 MST", value)
}
