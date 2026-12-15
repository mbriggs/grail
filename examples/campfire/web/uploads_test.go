package web

import (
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
