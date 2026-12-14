package job

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Environment is the application locale and named time zone captured at enqueue.
// An empty Locale leaves translation defaults to the application. An empty
// TimeZone uses UTC. Rails display names are preserved on the wire.
type Environment struct {
	Locale   string `json:"locale,omitempty"`
	TimeZone string `json:"timezone,omitempty"`
}

type environmentKey struct{}

type environmentState struct {
	Environment
	location *time.Location
}

// WithEnvironment scopes future submissions to env, including nested jobs.
func WithEnvironment(ctx context.Context, env Environment) (context.Context, error) {
	if !utf8.ValidString(env.Locale) || strings.IndexFunc(env.Locale, unicode.IsControl) >= 0 {
		return ctx, errors.New("job: invalid locale")
	}
	location, err := namedLocation(env.TimeZone)
	if err != nil {
		return ctx, fmt.Errorf("job: invalid time zone: %w", err)
	}
	return context.WithValue(ctx, environmentKey{}, environmentState{env, location}), nil
}

// CurrentEnvironment returns a copy of the current settings.
func CurrentEnvironment(ctx context.Context) Environment {
	state, _ := ctx.Value(environmentKey{}).(environmentState)
	return state.Environment
}

// Location resolves the current environment's zone without changing time.Local.
func Location(ctx context.Context) *time.Location {
	if state, ok := ctx.Value(environmentKey{}).(environmentState); ok {
		return state.location
	}
	return time.UTC
}

func namedLocation(zone string) (*time.Location, error) {
	// Rails maps UTC to Etc/UTC. Go's built-in location needs no zone files.
	if zone == "UTC" {
		return time.UTC, nil
	}
	if mapped, ok := railsZones[zone]; ok {
		zone = mapped
	}
	if zone == "Local" {
		return nil, errors.New("use a named time zone instead of Local")
	}
	return time.LoadLocation(zone)
}

func restoreEnvironment(ctx context.Context, data []byte) (context.Context, error) {
	if string(data) == "{}" && CurrentEnvironment(ctx) == (Environment{}) {
		return ctx, nil
	}
	scoped, err := applyEnvironment(ctx, data)
	if err != nil {
		empty, _ := WithEnvironment(ctx, Environment{})
		return empty, fmt.Errorf("%w: %w: execution environment: %w", ErrDeserialization, ErrInvalidPayload, err)
	}
	return scoped, nil
}

func applyEnvironment(ctx context.Context, data []byte) (context.Context, error) {
	var env Environment
	if err := unmarshalPayload(data, &env); err != nil {
		return nil, err
	}
	return WithEnvironment(ctx, env)
}

// Leave plain inserts compatible with queues installed before migration 16.
func environmentColumn(ctx context.Context, args []any) (string, string, []any) {
	env := CurrentEnvironment(ctx)
	if env == (Environment{}) {
		return "", "", args
	}
	return ",environment", fmt.Sprintf(",$%d", len(args)+1), append(args, env)
}
