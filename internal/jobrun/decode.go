package jobrun

import (
	"encoding/json"
	"errors"
	"fmt"
)

var (
	ErrDeserialization = errors.New("job: cannot deserialize arguments")
	ErrInvalidPayload  = errors.New("job: invalid payload")
)

// Decode distinguishes malformed stored arguments from errors that
// originate in a handler. Never persist a custom decoder's panic value.
func Decode(data []byte, dest any) (err error) {
	defer func() {
		if recover() != nil {
			err = fmt.Errorf("%w: %w: JSON unmarshaler panicked", ErrDeserialization, ErrInvalidPayload)
		}
	}()
	if err := json.Unmarshal(data, dest); err != nil {
		return fmt.Errorf("%w: %w: %w", ErrDeserialization, ErrInvalidPayload, err)
	}
	return nil
}
