package controllers

import (
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestEditorFailureKeepsNotice(t *testing.T) {
	notices, err := web.NewFlashStore[string]("store_flash", time.Minute, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	const path = "/products/new"
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
	seed := httptest.NewRecorder()
	if err := notices.Redirect(r, path, 0, "Try again")(seed); err != nil {
		t.Fatal(err)
	}
	for _, cookie := range seed.Result().Cookies() {
		r.AddCookie(cookie)
	}
	products := ProductsController{ApplicationController: New(nil, notices, "/products", webtest.Files(t), "")}
	products.Assets = testAssets(t)
	newProduct := products.Actions().New

	// Without form middleware the nested editor fails after the wrapper
	// writes the notice and the response stages its deletion cookie.
	w := httptest.NewRecorder()
	newProduct(w, r)
	if w.Code != http.StatusInternalServerError || w.Header().Get("Set-Cookie") != "" || strings.Contains(w.Body.String(), "Try again") || strings.Contains(w.Body.String(), "<html") {
		t.Fatal(w.Code, w.Header(), w.Body.String())
	}
	w = httptest.NewRecorder()
	web.FormProtection{}.Handler(newProduct).ServeHTTP(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `role="status">Try again</p>`) || !strings.Contains(w.Body.String(), "<title>New product · Stockroom</title>") {
		t.Fatal(w.Code, w.Body.String())
	}
}

// Include invalid input conversion and rendering through the HTTP entry point.
// A nil database makes an accidental write fail the benchmark.
func BenchmarkCreateRejected(b *testing.B) {
	// Supply the masked token the editor needs to render another form.
	// Keep middleware and parsing outside the measured action.
	r := httptest.NewRequestWithContext(b.Context(), http.MethodPost, "/products", nil)
	web.FormProtection{}.Handler(http.HandlerFunc(func(_ http.ResponseWriter, form *http.Request) {
		r = r.WithContext(form.Context())
	})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(b.Context(), http.MethodGet, "/products/new", nil))
	r.PostForm = url.Values{"product[name]": {" "}, "product[inventory_count]": {"twelve"}}
	products := ProductsController{ApplicationController: New(nil, nil, "/products", webtest.Files(b), "")}
	products.Assets = testAssets(b)
	create := products.Actions().Create
	b.ReportAllocs()
	for b.Loop() {
		w := httptest.NewRecorder()
		create(w, r)
		if w.Code != http.StatusUnprocessableEntity {
			b.Fatal(w.Code)
		}
	}
}

func TestVersionCannotBeAFile(t *testing.T) {
	actions := (ProductsController{ApplicationController: New(nil, nil, "/products", webtest.Files(t), "")}).Actions()
	for _, action := range []http.HandlerFunc{actions.Update, actions.Destroy} {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/products/1", nil)
		r.PostForm = url.Values{"version": {"0"}}
		r.MultipartForm = &multipart.Form{File: map[string][]*multipart.FileHeader{"version": {{Filename: "version.txt"}}}}
		w := httptest.NewRecorder()
		r.SetPathValue("id", "1")
		action(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatal(w.Code)
		}
	}
}
