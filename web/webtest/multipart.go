package webtest

import (
	"bytes"
	"cmp"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"testing"
)

// File is one uploaded part. Repeat Field to send multiple files.
type File struct {
	Field, Name string
	ContentType string // Client-declared type. Defaults to application/octet-stream.
	Data        []byte
}

// Multipart builds a browser POST for Session.Do or a handler test. Supply
// the same hidden fields as the form, including the token and method override.
// The authenticity token precedes large text fields and files. Values under
// one key retain their order, including checkbox fallbacks.
func Multipart(t testing.TB, path string, fields url.Values, files ...File) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	writeField := func(key string) {
		for _, value := range fields[key] {
			if err := writer.WriteField(key, value); err != nil {
				t.Fatal(err)
			}
		}
	}
	writeField("authenticity_token")
	for key := range fields {
		if key != "authenticity_token" {
			writeField(key)
		}
	}
	for _, file := range files {
		part, err := writer.CreatePart(textproto.MIMEHeader{
			"Content-Disposition": {multipart.FileContentDisposition(file.Field, file.Name)},
			"Content-Type":        {cmp.Or(file.ContentType, "application/octet-stream")},
		})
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
