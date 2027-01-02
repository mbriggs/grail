package web

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
)

// ReadJSON decodes a request's JSON body into T, which can hold nested objects.
// Return its error from the action. ErrorStatus gives malformed JSON or a value of the
// wrong type a 400, more than maxBytes a 413 and another media type a 415.
//
// It refuses null, a repeated name, anything after the value, and text with a NUL,
// which PostgreSQL can't store. It ignores names that T doesn't have, and leaves the
// zero value for those the body lacks, so check what the action needs. FormProtection
// has its own MaxBytes, but isn't required, so an API can call this too.
func ReadJSON[T any](r *http.Request, maxBytes int64) (T, error) {
	var zero, value T
	if maxBytes < 1 {
		return zero, errors.New("web: ReadJSON needs a size limit")
	}
	if media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || media != JSON {
		return zero, errUnsupportedMediaType
	}
	if r.Body == nil {
		return zero, errInvalidJSON
	}
	body, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, maxBytes))
	if _, large := errors.AsType[*http.MaxBytesError](err); large {
		return zero, err
	}
	// A body that ended early is the client's doing.
	if err != nil || bytes.Equal(bytes.TrimSpace(body), []byte("null")) || holdsNUL(body) || json.Unmarshal(body, &value) != nil {
		return zero, errInvalidJSON
	}
	return value, nil
}

// holdsNUL reports an escaped NUL in any name or text. JSON can't hold a bare one.
func holdsNUL(body []byte) bool {
	if !bytes.Contains(body, []byte(`\u0000`)) {
		return false
	}
	for d := jsontext.NewDecoder(bytes.NewReader(body)); ; {
		token, err := d.ReadToken()
		if err != nil {
			return false // Unmarshal reports what is wrong with it.
		}
		if token.Kind() == '"' && strings.ContainsRune(token.String(), 0) {
			return true
		}
	}
}

// JSONErrors is a Rescue filter for actions that only a script calls. It answers an
// error that ErrorStatus gives a 4xx, or a ThrottleError, with {"error": "..."} and that
// status. Others pass on to the Rescue filters declared before it, such as a parent
// controller's. If none answers, the error is reported as usual, and the script gets a 500
// in JSON that doesn't say what broke. A panic, and an error that no Rescue sees, such as a
// failed rollback, is answered as on any page.
//
//	{Rescue: web.JSONErrors[*DevicesController], Only: []string{"Create"}}
func JSONErrors[P controller](c P, _ context.Context, err error) (Response, error) {
	status := ErrorStatus(err)
	if status < 400 || status == http.StatusInternalServerError {
		c.base().failure = writeJSONFailure
		return nil, err
	}
	message := http.StatusText(status)
	switch status {
	case http.StatusBadRequest:
		message = "The request isn't valid"
	case http.StatusRequestEntityTooLarge:
		message = "The request is too large"
	case http.StatusUnsupportedMediaType:
		message = "Send the request as " + JSON
	case http.StatusTooManyRequests:
		message = "Too many requests. Try again later"
	case http.StatusServiceUnavailable:
		message = "Too busy. Try again soon"
	}
	return RenderJSON(map[string]string{"error": message + "."}, status), nil
}

func writeJSONFailure(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Type", JSON)
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusInternalServerError)
	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, `{"error":"Something went wrong. Try again."}`)
	}
}
