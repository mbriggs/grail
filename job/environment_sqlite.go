package job

import (
	"context"
	"encoding/json/v2"
	"fmt"
)

func sqliteEnvironment(ctx context.Context) ([]byte, error) {
	env := CurrentEnvironment(ctx)
	if env == (Environment{}) {
		return nil, nil
	}
	return json.Marshal(env)
}

// Never inherit the worker's settings, including in a stop callback
// after a failed decode. A missing zone on this host is a payload error.
func restoreSQLiteEnvironment(ctx context.Context, data []byte) (context.Context, error) {
	var env Environment
	if data == nil && CurrentEnvironment(ctx) == env {
		return ctx, nil
	}
	var err error
	if data != nil {
		err = json.Unmarshal(data, &env)
	}
	if err == nil {
		var scoped context.Context
		scoped, err = WithEnvironment(ctx, env)
		if err == nil {
			return scoped, nil
		}
	}
	empty, _ := WithEnvironment(ctx, Environment{})
	return empty, fmt.Errorf("%w: %w: execution environment: %w", ErrDeserialization, ErrInvalidPayload, err)
}
