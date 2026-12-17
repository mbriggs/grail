package job

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mbriggs/grail/calendar"
	"github.com/mbriggs/grail/internal/requestid"
)

// Environment carries application settings and an optional request identifier across enqueue.
// An empty Locale leaves translation defaults to the application. An empty
// TimeZone uses UTC. Rails display names are preserved on the wire.
type Environment struct {
	// RequestID is written to operational logs. Supply only a server-generated ID.
	RequestID string `json:"request_id,omitempty"`
	Locale    string `json:"locale,omitempty"`
	TimeZone  string `json:"timezone,omitempty"`
}

var requestIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

type environmentKey struct{}

type environmentState struct {
	Environment
	location       *time.Location
	requestAtScope string
}

// WithEnvironment scopes future submissions to env, including nested jobs.
func WithEnvironment(ctx context.Context, env Environment) (context.Context, error) {
	if env.RequestID != "" && !requestIDPattern.MatchString(env.RequestID) {
		return ctx, errors.New("job: invalid request ID")
	}
	if !utf8.ValidString(env.Locale) || strings.IndexFunc(env.Locale, unicode.IsControl) >= 0 {
		return ctx, errors.New("job: invalid locale")
	}
	location, err := calendar.LoadLocation(env.TimeZone)
	if err != nil {
		return ctx, fmt.Errorf("job: invalid time zone: %w", err)
	}
	return context.WithValue(ctx, environmentKey{}, environmentState{env, location, requestid.Get(ctx)}), nil
}

// CurrentEnvironment returns a copy of the current settings.
func CurrentEnvironment(ctx context.Context) Environment {
	state, _ := ctx.Value(environmentKey{}).(environmentState)
	// A new HTTP request supersedes any outer correlation ID. An explicit
	// environment inside that request wins, even when restoring a job
	// with no ID on a worker running in the request context.
	if id := requestid.Get(ctx); id != state.requestAtScope {
		state.RequestID = id
	}
	return state.Environment
}

// Location resolves the current environment's zone without changing time.Local.
func Location(ctx context.Context) *time.Location {
	if state, ok := ctx.Value(environmentKey{}).(environmentState); ok {
		return state.location
	}
	return time.UTC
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

// Skip JSON encoding for jobs without an environment.
func environmentColumn(ctx context.Context, args []any) (string, string, []any) {
	env := CurrentEnvironment(ctx)
	if env == (Environment{}) {
		return "", "", args
	}
	return ",environment", fmt.Sprintf(",$%d", len(args)+1), append(args, env)
}
