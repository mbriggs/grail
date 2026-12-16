package webtest

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// File is one uploaded part. Repeat Field to send multiple files.
type File struct {
	Field, Name string
	Data        []byte
}

// Multipart builds a browser POST for Session.Do or a handler test. Supply
// the same hidden fields as the form, including the token and method override.
// Values under one key retain their order, including checkbox fallbacks.
func Multipart(t testing.TB, path string, fields url.Values, files ...File) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for key, values := range fields {
		for _, value := range values {
			if err := writer.WriteField(key, value); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, file := range files {
		part, err := writer.CreateFormFile(file.Field, file.Name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(file.Data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), "POST", path, &body)
	r.Header.Set("Content-Type", writer.FormDataContentType())
	return r
}
