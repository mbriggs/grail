package web

import (
	"bytes"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestUploadSlots(t *testing.T) {
	entered, release := make(chan struct{}, 2), make(chan struct{})
	var calls atomic.Int32
	handler := limitUploads(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/hold" {
			entered <- struct{}{}
			<-release
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	send := func(path string, upload bool) int {
		r := httptest.NewRequest("POST", path, nil)
		r.MultipartForm = &multipart.Form{}
		if upload {
			r.MultipartForm.File = map[string][]*multipart.FileHeader{"file": {{Filename: "file.png"}}}
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code == http.StatusServiceUnavailable && w.Header().Get("Retry-After") != "1" {
			t.Error("missing retry delay")
		}
		return w.Code
	}
	done := make(chan int, 2)
	for range 2 {
		go func() { done <- send("/hold", true) }()
		select {
		case <-entered:
		case code := <-done:
			close(release)
			t.Fatalf("upload refused early: %d", code)
		}
	}
	if code := send("/", true); code != http.StatusServiceUnavailable {
		t.Errorf("saturated upload: %d", code)
	}
	if calls.Load() != 2 {
		t.Error("busy upload reached handler")
	}
	if code := send("/", false); code != http.StatusNoContent {
		t.Errorf("text-only form: %d", code)
	}
	close(release)
	for range 2 {
		if code := <-done; code != http.StatusNoContent {
			t.Error(code)
		}
	}
	if code := send("/", true); code != http.StatusNoContent {
		t.Errorf("retry: %d", code)
	}
}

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
