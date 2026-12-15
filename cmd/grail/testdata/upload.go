package web_test

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Send a real multipart submission through the shop's CSRF and routing stack.
func postFiles(t *testing.T, handler http.Handler, cookie, session *http.Cookie, token, path string, fields map[string]string, files []string, status int) *httptest.ResponseRecorder {
	t.Helper()
	var b bytes.Buffer
	parts := multipart.NewWriter(&b)
	if err := parts.WriteField("authenticity_token", token); err != nil {
		t.Fatal(err)
	}
	for key, value := range fields {
		if err := parts.WriteField(key, value); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range files {
		file, err := parts.CreateFormFile(key, "private-notes.txt")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(file, "A private <draft>"); err != nil {
			t.Fatal(err)
		}
	}
	if err := parts.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), "POST", path, &b)
	r.Header.Set("Content-Type", parts.FormDataContentType())
	r.AddCookie(cookie)
	if session != nil {
		r.AddCookie(session)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("multipart %s got %d, want %d", path, w.Code, status)
	}
	if status == 422 {
		for _, secret := range []string{"private-notes.txt", "A private", fields["import_key"]} {
			if secret != "" && strings.Contains(w.Body.String(), secret) {
				t.Fatal("rejected submission disclosed a secret")
			}
		}
	}
	return w
}
