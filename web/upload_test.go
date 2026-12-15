package web_test

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"grail/web"
)

func TestMultipartForms(t *testing.T) {
	handler := web.FormsWithLimit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			w.Write([]byte(web.Token(r)))
			return
		}
		if r.Method != "PATCH" || r.PostForm.Get("name") != "Tea" || r.MultipartForm == nil || len(r.MultipartForm.File["photo"]) != 1 {
			t.Fatal("fields, file or method lost")
		}
		w.WriteHeader(204)
	}), 2048)
	first := httptest.NewRecorder()
	handler.ServeHTTP(first, httptest.NewRequest("GET", "/", nil))
	cookie := first.Result().Cookies()[0]
	for _, tc := range []struct {
		token, extra string
		size, status int
	}{
		{first.Body.String(), "", 16, 204},
		{"invalid", "", 16, 403},
		{first.Body.String(), "", 4096, 413},
		{first.Body.String(), "scalar", 16, 400},
		{first.Body.String(), "file", 16, 400},
		{"invalid", "scalar", 16, 403},
	} {
		var data bytes.Buffer
		parts := multipart.NewWriter(&data)
		parts.WriteField("authenticity_token", tc.token)
		parts.WriteField("_method", "PATCH")
		switch tc.extra {
		case "scalar":
			parts.WriteField("_method", "DELETE")
		case "file":
			if _, err := parts.CreateFormFile("_method", "file"); err != nil {
				t.Fatal(err)
			}
		}
		parts.WriteField("name", "Tea")
		file, err := parts.CreateFormFile("photo", "tea.png")
		if err != nil {
			t.Fatal(err)
		}
		file.Write(make([]byte, tc.size))
		parts.Close()
		r := httptest.NewRequest("POST", "/?name=ignored&_method=DELETE", &data)
		r.Header.Set("Content-Type", parts.FormDataContentType())
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Errorf("got %d, want %d", w.Code, tc.status)
		}
	}
}
