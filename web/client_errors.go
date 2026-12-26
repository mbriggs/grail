package web

import (
	"database/sql"
	"errors"
	"net/http"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/params"
)

// ErrorStatus returns the default HTTP status for a failed action. A nil
// error returns zero. Only a ThrottleError can give a 503. Unknown errors, multiple failures and failed
// rollbacks return 500.
// Use it to customize a client response and return the original error for
// anything else so Failure can report it.
func ErrorStatus(err error) int {
	if err == nil {
		return 0
	}
	if errtree.Single(err, nil) {
		if status := clientStatus(err); status != 0 {
			return status
		}
	}
	return http.StatusInternalServerError
}

// ClientErrors maps application sentinels to HTTP 4xx statuses. A mapping
// handles wrapped errors without exposing the wrapper text. Finish the
// mapping before sharing it across requests.
type ClientErrors map[error]int

// Status returns the configured 4xx status for a single known failure.
// Nil returns zero. Missing, conflicting and invalid mappings return 500.
// Use ErrorStatus for the framework's built-in response codes.
func (codes ClientErrors) Status(err error) int {
	if err == nil {
		return 0
	}
	if !errtree.Single(err, nil) {
		return http.StatusInternalServerError
	}
	status := 0
	for target, code := range codes {
		if !errors.Is(err, target) {
			continue
		}
		if code < 400 || code >= 500 || status != 0 && status != code {
			return http.StatusInternalServerError
		}
		status = code
	}
	if status == 0 {
		return http.StatusInternalServerError
	}
	return status
}

// Respond returns a bodyless response for a known rejection. Other errors
// pass through unchanged so Failure can render or report them.
func (codes ClientErrors) Respond(err error) (Response, error) {
	if status := codes.Status(err); status >= 400 && status < 500 {
		return Head(status), nil
	}
	return nil, err
}

func isError[E error](err error) bool {
	_, ok := errors.AsType[E](err)
	return ok
}

// The caller has established that err is a single failure.
func clientStatus(err error) int {
	if refusal := throttled(err); refusal != nil {
		return refusal.Status
	}
	switch {
	case errors.Is(err, errInvalidJSON), errors.Is(err, errUnexpectedFile), errors.Is(err, errInvalidForm), errors.Is(err, ErrNoFile), errors.Is(err, params.ErrIndexed), errors.Is(err, params.ErrScalar):
		return http.StatusBadRequest
	case errors.Is(err, params.ErrRowConflict):
		return http.StatusConflict
	case isError[invalidRows](err):
		return http.StatusUnprocessableEntity
	case errors.Is(err, errUnsupportedMediaType):
		return http.StatusUnsupportedMediaType
	}
	if isError[*http.MaxBytesError](err) {
		return http.StatusRequestEntityTooLarge
	}
	if errors.Is(err, sql.ErrNoRows) {
		return http.StatusNotFound
	}
	return 0
}

// InvalidInput returns a bare 400 for a field the application rejected.
// Pass the parsing error, or nil for a rule enforced by the controller.
// Joined failures and failed rollbacks go to Failure with both causes intact.
func InvalidInput(err error) (Response, error) {
	if err != nil && !errtree.Single(err, nil) {
		return nil, err
	}
	return Head(http.StatusBadRequest), nil
}

// ValidationMessage returns the matching sentinel's own text. Wrappers may
// include private data. Propagate the original error if no message matches.
func ValidationMessage(err error, allowed ...error) (string, bool) {
	if errtree.Single(err, nil) {
		for _, known := range allowed {
			if known != nil && errors.Is(err, known) {
				return known.Error(), true
			}
		}
	}
	return "", false
}
