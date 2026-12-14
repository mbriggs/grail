package job

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// ZonedTime preserves an instant and its named location through JSON.
// Use time.Time when only the instant matters. The job's execution
// environment and the location of each argument are independent.
type ZonedTime struct{ time.Time }

type zonedArgument struct {
	Value *time.Time `json:"value"`
	Zone  string     `json:"time_zone"`
}

func argumentLocation(name string) (*time.Location, error) {
	if name == "" || name == "Local" {
		return nil, errors.New("job: zoned time needs a named location")
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("job: invalid argument time zone: %w", err)
	}
	return loc, nil
}

func (t ZonedTime) MarshalJSON() ([]byte, error) {
	name := t.Location().String()
	loc, err := argumentLocation(name)
	if err != nil {
		return nil, err
	}
	// A fixed zone can have a valid IANA name but a different offset.
	_, offset := t.Zone()
	if _, actual := t.In(loc).Zone(); offset != actual {
		return nil, errors.New("job: offset disagrees with argument time zone")
	}
	// UTC also handles historical offsets that include seconds. RFC 3339
	// numeric offsets only carry hours and minutes.
	instant := t.UTC()
	return json.Marshal(zonedArgument{Value: &instant, Zone: name})
}

func (t *ZonedTime) UnmarshalJSON(data []byte) error {
	var arg zonedArgument
	if err := json.Unmarshal(data, &arg); err != nil {
		return err
	}
	if arg.Value == nil {
		return errors.New("job: missing zoned time value")
	}
	// MarshalJSON stores the instant in UTC. A numeric offset can move an
	// otherwise valid four-digit year outside the JSON timestamp range.
	if year := arg.Value.UTC().Year(); year < 0 || year > 9999 {
		return errors.New("job: zoned time outside JSON range in UTC")
	}
	loc, err := argumentLocation(arg.Zone)
	if err != nil {
		return err
	}
	t.Time = arg.Value.In(loc)
	return nil
}
