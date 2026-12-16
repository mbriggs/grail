package web

import (
	"bytes"
	"errors"
	"io"
	"mime/multipart"
	"net/http/httptest"
	"testing"
)

func TestSingleUpload(t *testing.T) {
	t.Parallel()
	invalid := errors.New("invalid file field")
	for _, tc := range []struct {
		name      string
		filenames []string
		content   string
		want      string
		reject    bool
	}{
		{"omitted", nil, "", "", false},
		{"unselected", []string{""}, "", "", false},
		{"empty file", []string{"x"}, "", "x", false},
		{"at limit", []string{"x"}, "abcd", "x", false},
		{"over limit", []string{"x"}, "abcde", "", true},
		{"text", []string{""}, "abc", "", true},
		{"two blanks", []string{"", ""}, "", "", true},
		{"two files", []string{"x", "x"}, "", "", true},
		{"mixed", []string{"x", ""}, "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body bytes.Buffer
			form := multipart.NewWriter(&body)
			for _, name := range tc.filenames {
				part, err := form.CreateFormFile("photo", name)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := io.WriteString(part, tc.content); err != nil {
					t.Fatal(err)
				}
			}
			if err := form.Close(); err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest("POST", "/?photo=ignored", &body)
			r.Header.Set("Content-Type", form.FormDataContentType())
			if err := r.ParseMultipartForm(0); err != nil {
				t.Fatal(err)
			}
			defer r.MultipartForm.RemoveAll()
			got, err := singleUpload(r, "photo", 4, invalid)
			if tc.reject != errors.Is(err, invalid) || !tc.reject && err != nil {
				t.Fatalf("unexpected upload error %v", err)
			}
			if tc.want == "" {
				if got != nil {
					t.Fatal("unexpected upload")
				}
			} else if got == nil || got.Filename != tc.want || got.Data == nil || string(got.Data) != tc.content {
				t.Fatalf("upload = %#v", got)
			}
		})
	}
}
