package web

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"

	"github.com/mbriggs/grail/internal/formkey"
	"github.com/mbriggs/grail/params"
)

// JSONOrForm accepts application/json or a parsed browser form. Use it
// inside FormProtection on writes, after the request body has been bounded.
// For JSON, root names a required nested object. Pass "" for the whole
// object. For a form the result is nil, nil and the parsed fields remain
// available to Permitted, FormEdit or FormText. Query values never participate.
func JSONOrForm(r *http.Request, root string) (map[string]json.RawMessage, error) {
	if Token(r) == "" || r.Method == http.MethodGet || r.Method == http.MethodHead {
		return nil, errors.New("web: JSONOrForm requires a write inside FormProtection")
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return nil, ErrUnsupportedMediaType
	}
	switch media {
	case "application/x-www-form-urlencoded", "multipart/form-data":
		return nil, nil
	case JSON:
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		object, ok := params.JSONObject(body)
		if ok && root != "" {
			object, ok = params.JSONObject(object[root])
		}
		if !ok {
			return nil, ErrInvalidJSON
		}
		return object, nil
	default:
		return nil, ErrUnsupportedMediaType
	}
}

// Failure maps these input errors to HTTP 400 and 415 respectively.
var (
	ErrInvalidJSON          = errors.New("web: expected a JSON object")
	ErrUnsupportedMediaType = errors.New("web: expected JSON or form data")
)

// FormText reads one text field from a parsed, file-free form body.
// It ignores the query string and rejects missing, repeated, invalid UTF-8
// or NUL-containing values. An explicitly empty string is valid.
func FormText(r *http.Request, name string) (string, error) {
	if r.MultipartForm != nil && len(r.MultipartForm.File) > 0 {
		return "", errors.New("web: unexpected file in text form")
	}
	return params.Scalar[string](r.PostForm[name])
}

// FormIDs reads a repeated field such as "user_ids[]" from the parsed
// form body. It preserves order and duplicates and returns nil for omission.
// Each ID must be a positive decimal int64. A file with the same name or
// any invalid value rejects the whole list.
func FormIDs(r *http.Request, name string) ([]int64, error) {
	if r.MultipartForm != nil && len(r.MultipartForm.File[name]) != 0 {
		return nil, errors.New("web: unexpected file in ID list")
	}
	values := r.PostForm[name]
	if len(values) == 0 {
		return nil, nil
	}
	ids := make([]int64, len(values))
	for i, raw := range values {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id < 1 {
			return nil, errors.New("web: invalid form ID")
		}
		ids[i] = id
	}
	return ids, nil
}

// Permitted reads a new input from a parsed form body. Fields omitted by
// the client keep their zero values. Use pointer fields to track omission.
func Permitted[T any](r *http.Request, fields params.Selection[T]) (T, error) {
	var zero T
	return FormEdit(r, fields)(zero)
}

// FormEdit returns a partial edit to apply to an authorized record during
// this request. Call after Forms has parsed the body. Query parameters
// never participate. A file under a selected scalar key rejects the edit.
func FormEdit[T any](r *http.Request, fields params.Selection[T]) func(T) (T, error) {
	return func(old T) (T, error) {
		if r.MultipartForm != nil {
			return fields.ApplyMultipart(old, r.MultipartForm)
		}
		return fields.Apply(old, r.PostForm)
	}
}

// CheckMultipart rejects files submitted under bound scalar names, including
// when a text part with the same name is also present. Call after binding
// controls and before Valid. Files under other names remain available.
func (f *Form[T]) CheckMultipart(form *multipart.Form) {
	if form == nil || len(form.File) == 0 {
		return
	}
	alternate := formkey.Alternates(f.scope, form.File, nil)
	for i := range f.Fields {
		field := &f.Fields[i]
		if len(form.File[field.Name]) != 0 || alternate[field.column] {
			field.reject("unexpected_file", "Expected a text value.")
		}
	}
}

// SingleFile reads one optional file field after Forms has parsed the request.
// An omitted or unselected control returns (nil, true). Mixed, repeated,
// nonempty text or oversized parts return (nil, false). Open and close the
// file within the request. The filename and content type come from the client.
func SingleFile(r *http.Request, name string, maxBytes int64) (*multipart.FileHeader, bool) {
	values := r.PostForm[name]
	if len(values) > 1 || len(values) == 1 && values[0] != "" {
		return nil, false
	}
	if r.MultipartForm == nil || len(r.MultipartForm.File[name]) == 0 {
		return nil, true
	}
	files := r.MultipartForm.File[name]
	if len(values) != 0 || len(files) != 1 || files[0].Size > maxBytes {
		return nil, false
	}
	return files[0], true
}

// ReadUpload reads a small file accepted by SingleFile during this request.
// It closes the file before returning and rejects incomplete reads.
// For streaming, use header.Open directly.
func ReadUpload(header *multipart.FileHeader) ([]byte, error) {
	if header == nil || header.Size < 0 {
		return nil, http.ErrMissingFile
	}
	file, err := header.Open()
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, header.Size+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != header.Size {
		return nil, errors.New("web: upload size changed after parsing")
	}
	return data, nil
}

// UploadLimit shares a bound on expensive file processing across handlers.
type UploadLimit struct{ slots chan struct{} }

// NewUploadLimit allows n simultaneous uploads. The limit must be positive.
func NewUploadLimit(n int) *UploadLimit {
	if n < 1 {
		panic("web: expected a positive upload limit")
	}
	return &UploadLimit{make(chan struct{}, n)}
}

// Try reserves one processing slot without waiting. Return the busy response
// (503 with Retry-After) when non-nil. Otherwise defer release exactly once.
func (l *UploadLimit) Try() (release func(), busy Response) {
	select {
	case l.slots <- struct{}{}:
		return func() { <-l.slots }, nil
	default:
		return nil, uploadsBusy
	}
}

func uploadsBusy(w http.ResponseWriter) error {
	w.Header().Set("Retry-After", "1")
	http.Error(w, "Uploads busy. Try again.", http.StatusServiceUnavailable)
	return nil
}

// Handler admits parsed file uploads. Wrap it inside FormProtection so
// invalid CSRF tokens and ordinary text forms never compete for slots.
func (l *UploadLimit) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.MultipartForm != nil && len(r.MultipartForm.File) != 0 {
			release, busy := l.Try()
			if busy != nil {
				busy(w)
				return
			}
			defer release()
		}
		next.ServeHTTP(w, r)
	})
}
