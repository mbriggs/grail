package jobrun

import (
	"bytes"
	"context"
	"errors"
)

type OccurrenceKey struct{}

// Around guards synchronous callbacks. Only an intentional omission of
// next can veto a submission. A failed or interrupted next cannot be hidden.
func Around[N ~func(context.Context) error](hook func(N) error, run N) error {
	var called, closed, repeated bool
	var failure error
	defer func() { closed = true }()
	err := hook(func(inner context.Context) error {
		if closed || called {
			repeated = true
			return ErrNext
		}
		called = true
		// A hook recovering a panic cannot accidentally acknowledge the job.
		failure = ErrIncomplete
		failure = run(inner)
		return failure
	})
	if repeated {
		return errors.Join(ErrNext, failure, err)
	}
	if failure != nil && !errors.Is(err, failure) {
		if err == nil {
			return failure
		}
		return errors.Join(failure, err)
	}
	if !called && err == nil {
		return ErrHookSkipped
	}
	return err
}

var (
	// Keep the local control signal private. A handler may itself return
	// ErrAborted from a nested enqueue that needs its own retry policy.
	ErrAborted     = errors.New("job: aborted by hook")
	ErrHookSkipped = errors.New("job: hook skipped next")
	ErrNext        = errors.New("job: next must run at most once within the hook")
	ErrIncomplete  = errors.New("job: next did not return")
)

// Stored decodes an entry for a producer and returns the payload to write
// after the hook. Preserve unknown fields when the typed value is unchanged.
func Stored[T any](data []byte, value *T, encode func(any) ([]byte, error)) (func() ([]byte, error), error) {
	if err := Decode(data, value); err != nil {
		return nil, err
	}
	before, err := encode(*value)
	if err != nil {
		return nil, err
	}
	return func() ([]byte, error) {
		after, err := encode(*value)
		if err == nil && bytes.Equal(before, after) {
			return data, nil
		}
		return after, err
	}, nil
}
