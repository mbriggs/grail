package testcases

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"

	"github.com/mbriggs/grail/internal/wirejson"
)

// Range is the job payload shared by the PostgreSQL and SQLite test suites.
// It represents an inclusive start and an inclusive or exclusive end.
// A nil endpoint is unbounded. T is the type of a non-null endpoint.
type Range[T any] struct {
	Begin      *T   `json:"begin"`
	End        *T   `json:"end"`
	ExcludeEnd bool `json:"exclude_end"`
}

type rangeArgument struct {
	Begin      jsontext.Value `json:"begin"`
	End        jsontext.Value `json:"end"`
	ExcludeEnd *bool          `json:"exclude_end"`
}

// UnmarshalJSON distinguishes a missing endpoint from an explicitly unbounded
// one so a malformed payload cannot silently widen a query.
func (r *Range[T]) UnmarshalJSON(data []byte) error {
	var wire rangeArgument
	if err := json.Unmarshal(data, &wire, wirejson.Stored()); err != nil {
		return err
	}
	if wire.ExcludeEnd == nil || wire.Begin == nil || wire.End == nil {
		return errors.New("job: incomplete range")
	}
	var value Range[T]
	if err := json.Unmarshal(wire.Begin, &value.Begin, wirejson.Stored()); err != nil {
		return err
	}
	if err := json.Unmarshal(wire.End, &value.End, wirejson.Stored()); err != nil {
		return err
	}
	value.ExcludeEnd = *wire.ExcludeEnd
	*r = value
	return nil
}

func (r Range[T]) MarshalJSON() ([]byte, error) {
	endpoint := func(v *T) (jsontext.Value, error) {
		if v == nil {
			return nil, nil
		}
		raw, err := json.Marshal(v, wirejson.Stored())
		if err == nil && bytes.Equal(raw, []byte("null")) {
			return nil, errors.New("job: range endpoint encoded as null")
		}
		return raw, err
	}
	begin, err := endpoint(r.Begin)
	if err != nil {
		return nil, err
	}
	end, err := endpoint(r.End)
	if err != nil {
		return nil, err
	}
	return json.Marshal(rangeArgument{begin, end, &r.ExcludeEnd}, wirejson.Stored())
}
