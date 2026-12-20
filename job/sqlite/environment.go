package sqlitejob

import (
	"context"
	"encoding/json/v2"
	"fmt"

	"github.com/mbriggs/grail/job"
)

func environment(ctx context.Context) ([]byte, error) {
	env := job.CurrentEnvironment(ctx)
	if env == (job.Environment{}) {
		return nil, nil
	}
	return json.Marshal(env)
}

// Never inherit the worker's settings, including in a stop callback
// after a failed decode. A missing zone on this host is a payload error.
func restoreEnvironment(ctx context.Context, data []byte) (context.Context, error) {
	var env job.Environment
	if data == nil && job.CurrentEnvironment(ctx) == env {
		return ctx, nil
	}
	var err error
	if data != nil {
		err = json.Unmarshal(data, &env)
	}
	if err == nil {
		var scoped context.Context
		scoped, err = job.WithEnvironment(ctx, env)
		if err == nil {
			return scoped, nil
		}
	}
	empty, _ := job.WithEnvironment(ctx, job.Environment{})
	return empty, fmt.Errorf("%w: %w: execution environment: %w", job.ErrDeserialization, job.ErrInvalidPayload, err)
}
