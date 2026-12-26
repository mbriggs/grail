package mcp

import (
	"database/sql"
	"errors"

	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/report"
)

// Code says what kind of failure an Error is, for an agent to act on. An application can
// add its own.
type Code string

const (
	NotFound      Code = "not_found"
	InvalidParams Code = "invalid_params"
	// GuardFailed is a rule of the application, or a state, that rules the call out.
	GuardFailed Code = "guard_failed"
	// Stale means that the record moved on since the agent read it.
	Stale Code = "stale"
	// Conflict means that something else is changing the same thing.
	Conflict  Code = "conflict"
	Forbidden Code = "forbidden"
	// Declined means that the person who was asked said no.
	Declined Code = "declined"
	// ConfirmRequired and PreviewChanged are for a destructive tool, which has to
	// show its preview again.
	ConfirmRequired Code = "confirm_required"
	PreviewChanged  Code = "preview_changed"
	NoWorker        Code = "no_worker"
	Timeout         Code = "timeout"
	Busy            Code = "busy"
)

// retryable reports whether the same call can work later.
func (c Code) retryable() bool {
	return c == Conflict || c == NoWorker || c == Timeout || c == Busy
}

// Call is a tool and its arguments, ready to send.
type Call struct {
	Tool string         `json:"tool"`
	Args map[string]any `json:"args"`
}

// Error is a failure that an agent can read.
type Error struct {
	Code    Code
	Message string
	// Pointer is where in the arguments the mistake is, as in /filter/state.
	Pointer string
	// Fix are calls to send instead.
	Fix []Call
	// Final overrides a code that can usually be tried again.
	Final bool
	// Details are more fields of the answer.
	Details map[string]any
}

func (e *Error) Error() string { return string(e.Code) + ": " + e.Message }

func (e *Error) MarshalJSON() ([]byte, error) {
	fields := map[string]any{}
	for name, value := range e.Details {
		fields[name] = value
	}
	fields["code"], fields["message"], fields["retryable"] = e.Code, e.Message, e.Code.retryable() && !e.Final
	if e.Pointer != "" {
		fields["pointer"] = e.Pointer
	}
	// One call is sent as itself, and more as a list.
	switch len(e.Fix) {
	case 0:
	case 1:
		fields["fix"] = e.Fix[0]
	default:
		fields["fix"] = e.Fix
	}
	return encode(fields)
}

// gone reports that a record isn't there, and that nothing else went wrong.
func gone(err error) bool {
	e := known(err)
	return e != nil && e.Code == NotFound
}

// known turns what the database says into an Error, or returns nil for a failure that
// only a developer can fix.
func known(err error) *Error {
	if !report.Single(err) {
		return nil // A cleanup that failed as well has to be reported.
	}
	if e, ok := errors.AsType[*Error](err); ok {
		return e
	}
	if errors.Is(err, sql.ErrNoRows) {
		return &Error{Code: NotFound, Message: "the record is gone; find it again"}
	}
	if record.IsRetryable(err) {
		return &Error{Code: Conflict, Message: "another write held the same records; try again"}
	}
	if state, ok := errors.AsType[interface {
		error
		SQLState() string
	}](err); ok && state.SQLState() == "57014" {
		return &Error{Code: Timeout, Message: "a query took too long; narrow the call, as with a filter or a smaller limit, or try again"}
	}
	return nil
}
