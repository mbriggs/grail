package jobrun

import (
	"encoding/json/v2"
	"errors"
	"fmt"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/wirejson"
)

var (
	ErrBatchFinished   = errors.New("job: batch already finished")
	ErrSerialization   = errors.New("job: cannot serialize arguments")
	ErrDeserialization = errors.New("job: cannot deserialize arguments")
	ErrInvalidPayload  = errors.New("job: invalid payload")
)

// Encode preserves the JSON error and any application marshaler cause.
// The storage adapter checks restrictions beyond JSON, such as JSONB's NUL ban.
func Encode(value any) ([]byte, error) {
	data, err := json.Marshal(value, wirejson.Stored())
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSerialization, err)
	}
	return data, nil
}

// Decode distinguishes malformed stored arguments from errors that
// originate in a handler. Never persist a custom decoder's panic value.
func Decode(data []byte, dest any) (err error) {
	defer func() {
		if v := recover(); v != nil {
			assert.Rethrow(v)
			err = fmt.Errorf("%w: %w: JSON unmarshaler panicked", ErrDeserialization, ErrInvalidPayload)
		}
	}()
	if err := json.Unmarshal(data, dest, wirejson.Stored()); err != nil {
		return fmt.Errorf("%w: %w: %w", ErrDeserialization, ErrInvalidPayload, err)
	}
	return nil
}
