package web_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

func cleanupForm(t *testing.T, form *multipart.Form) {
	t.Helper()
	if err := form.RemoveAll(); err != nil {
		t.Error(err)
	}
}

func TestMultipartForms(t *testing.T) {
	handler := web.FormProtection{MaxBytes: 2048}.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			testcases.WriteString(t, w, web.Token(r))
			return
		}
		if r.Method != "PATCH" || r.PostForm.Get("name") != "Tea" || r.MultipartForm == nil || len(r.MultipartForm.File["photo"]) != 1 {
			t.Fatal("fields, file or method lost")
		}
		w.WriteHeader(204)
	}))
	first := httptest.NewRecorder()
	handler.ServeHTTP(first, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil))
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
		write := func(key, value string) {
			t.Helper()
			if err := parts.WriteField(key, value); err != nil {
				t.Fatal(err)
			}
		}
		write("authenticity_token", tc.token)
		write("_method", "PATCH")
		switch tc.extra {
		case "scalar":
			write("_method", "DELETE")
		case "file":
			if _, err := parts.CreateFormFile("_method", "file"); err != nil {
				t.Fatal(err)
			}
		}
		write("name", "Tea")
		file, err := parts.CreateFormFile("photo", "tea.png")
		if err != nil {
			t.Fatal(err)
		}
		if n, writeErr := file.Write(make([]byte, tc.size)); writeErr != nil || n != tc.size {
			t.Fatalf("uploaded %d of %d bytes: %v", n, tc.size, writeErr)
		}
		testcases.Close(t, parts)
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/?name=ignored&_method=DELETE", &data)
		r.Header.Set("Content-Type", parts.FormDataContentType())
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Errorf("got %d, want %d", w.Code, tc.status)
		}
	}
}

func TestMultipartControls(t *testing.T) {
	type product struct {
		Name   string `db:"name"`
		Active bool   `db:"active"`
	}
	const active = model.Field[product, bool]("active")
	const name = model.Field[product, string]("name")
	submitted := url.Values{"product[active]": {"0", "1"}, "product[name]": {"Tea"}}
	for _, tc := range []struct{ key, rejected string }{
		{"", ""}, {"photo", ""}, {"product[other][]", ""},
		{"product[active]", "product[active]"}, {"product[name]", "product[name]"},
		{"product[name][0]", "product[name]"}, {"product[active(1i)]", "product[active]"},
	} {
		key := tc.key
		var parts *multipart.Form
		if key != "" {
			parts = &multipart.Form{File: map[string][]*multipart.FileHeader{key: {{Filename: "notes"}}}}
		}
		f := web.Bind(params.Permit(active, name).Must(), "/products", 0, &http.Request{PostForm: submitted, MultipartForm: parts})
		web.Checkbox(&f, active, "Active", false)
		web.Text(&f, name, "Name", "")
		for range 2 {
			if f.Valid(model.Errors[product]{}) != (tc.rejected == "") {
				t.Fatal(key, f)
			}
			if tc.rejected != "" && (len(f.Issues) != 1 || f.Issues[0].Code != "unexpected_file") {
				t.Fatal(key, f.Issues)
			}
			for _, field := range f.Fields {
				if (field.Error != "") != (field.Name == tc.rejected) {
					t.Fatal(key, field)
				}
			}
		}
	}
}

func TestMultipartEdit(t *testing.T) {
	type item struct {
		Name   string `db:"name"`
		Active bool   `db:"active"`
	}
	const name = model.Field[item, string]("name")
	const active = model.Field[item, bool]("active")
	selection := params.Permit(name, active)
	old := item{Name: "old", Active: true}
	for _, tc := range []struct {
		file              string
		flags             []string
		full, partial, on bool
	}{
		{flags: []string{"0", "1"}, file: "photo", full: true, partial: true, on: true},
		{flags: []string{"0"}, file: "", full: true, partial: true, on: false},
		{flags: nil, file: "", full: false, partial: true, on: true},
		{flags: []string{"1", "0"}, file: "", full: false, partial: false, on: false},
		{flags: []string{"0", "1"}, file: "item[name]", full: false, partial: false, on: false},
		{flags: []string{"0"}, file: "item[active]", full: false, partial: false, on: false},
		{flags: nil, file: "item[active]", full: false, partial: false, on: false},
	} {
		var body bytes.Buffer
		parts := multipart.NewWriter(&body)
		if err := parts.WriteField("item[name]", "new"); err != nil {
			t.Fatal(err)
		}
		for _, v := range tc.flags {
			if err := parts.WriteField("item[active]", v); err != nil {
				t.Fatal(err)
			}
		}
		if tc.file != "" {
			if _, err := parts.CreateFormFile(tc.file, "ignored"); err != nil {
				t.Fatal(err)
			}
		}
		if err := parts.Close(); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/?item[active]=0", &body)
		r.Header.Set("Content-Type", parts.FormDataContentType())
		if err := r.ParseMultipartForm(1024); err != nil {
			t.Fatal(err)
		}
		defer cleanupForm(t, r.MultipartForm)
		f := web.Bind(selection, "/items", 1, r)
		title := web.Text(&f, name, "Name", old.Name)
		flag := web.Checkbox(&f, active, "Active", old.Active)

		got, err := selection.ApplyMultipart(old, r.MultipartForm)
		if edited, editErr := web.Edit(r, selection)(old); edited != got || (editErr == nil) != (err == nil) {
			t.Fatalf("form edit = %+v, %v, want %+v, %v", edited, editErr, got, err)
		}
		input, inputErr := web.Permitted(r, selection)
		if (inputErr == nil) != tc.partial || tc.partial && (input.Name != "new" || input.Active != (tc.on && tc.flags != nil)) || !tc.partial && input != (item{}) {
			t.Fatalf("permitted %+v = %+v, %v", tc, input, inputErr)
		}
		want := old
		if tc.partial {
			want = item{"new", tc.on}
		}
		if f.Valid(model.Errors[item]{}) != tc.full || tc.full && (flag != tc.on || title != "new") || (err == nil) != tc.partial || got != want {
			t.Fatalf("%+v: full %+v, edit %+v, %v", tc, f.Fields, got, err)
		}
	}
}

func TestUploadSlots(t *testing.T) {
	entered, release := make(chan struct{}, 2), make(chan struct{})
	var calls atomic.Int32
	handler := web.FormProtection{MaxUploads: 2}.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			testcases.WriteString(t, w, web.Token(r))
			return
		}
		calls.Add(1)
		if r.URL.Path == "/hold" {
			entered <- struct{}{}
			<-release
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	seed := httptest.NewRecorder()
	handler.ServeHTTP(seed, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil))
	cookie := seed.Result().Cookies()[0]
	send := func(path string, upload bool) int {
		var files []webtest.File
		if upload {
			files = []webtest.File{{Field: "file", Name: "file.png"}}
		}
		token := seed.Body.String()
		if path == "/invalid" {
			token = "wrong"
		}
		r := webtest.Multipart(t, path, url.Values{"authenticity_token": {token}}, files...)
		r.AddCookie(cookie)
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
	if code := send("/invalid", true); code != http.StatusForbidden {
		t.Errorf("invalid token must be rejected before admission: %d", code)
	}
	if calls.Load() != 2 {
		t.Error("busy upload reached handler")
	}
	if code := send("/", false); code != http.StatusServiceUnavailable {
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

func TestFormIDs(t *testing.T) {
	const key = "user_ids[]"
	for _, tc := range []struct {
		values []string
		file   string
		want   []int64
		valid  bool
	}{
		{nil, "", nil, true},
		{[]string{"2", "1", "2"}, "photo", []int64{2, 1, 2}, true},
		{[]string{"01", "+3", "9223372036854775807"}, "", []int64{1, 3, 9223372036854775807}, true},
		{nil, key, nil, false},
		{[]string{"2"}, key, nil, false},
		{[]string{"2", ""}, "", nil, false},
		{[]string{"2", "0", "3"}, "", nil, false},
		{[]string{"-1"}, "", nil, false},
		{[]string{" 2"}, "", nil, false},
		{[]string{"9223372036854775808"}, "", nil, false},
		{[]string{"2", "secret", "3"}, "", nil, false},
	} {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/?user_ids%5B%5D=42", nil)
		r.PostForm = url.Values{key: tc.values}
		r.Form = url.Values{key: {"42"}}
		if tc.file != "" {
			r.MultipartForm = &multipart.Form{File: map[string][]*multipart.FileHeader{tc.file: {{Filename: "secret"}}}}
		}
		got, err := web.FormIDs(r, key)
		if !slices.Equal(got, tc.want) || (got == nil) != (tc.want == nil) || (err == nil) != tc.valid || err != nil && strings.Contains(err.Error(), "secret") {
			t.Errorf("%+v: %v, %v", tc, got, err)
		}
	}
}

func TestFormText(t *testing.T) {
	for _, tc := range []struct {
		file   string
		want   string
		values []string
		valid  bool
	}{
		{values: nil, file: "", want: "", valid: false},
		{values: []string{""}, file: "", want: "", valid: true},
		{values: []string{"☀"}, file: "", want: "☀", valid: true},
		{values: []string{"a", "a"}, file: "", want: "", valid: false},
		{values: []string{"x\x00"}, file: "", want: "", valid: false},
		{values: []string{"\xff"}, file: "", want: "", valid: false},
		{values: []string{"a"}, file: "name", want: "", valid: false},
		{values: []string{"a"}, file: "other", want: "", valid: false},
	} {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/?name=query", nil)
		r.PostForm = url.Values{"name": tc.values}
		if tc.file != "" {
			r.MultipartForm = &multipart.Form{File: map[string][]*multipart.FileHeader{tc.file: {{Filename: "photo"}}}}
		}
		got, err := web.ParamText(r, "name")
		if got != tc.want || (err == nil) != tc.valid {
			t.Errorf("%+v: %q, %v", tc, got, err)
		}
	}
}

func TestSingleFile(t *testing.T) {
	blank := webtest.File{Field: "photo"}
	full := webtest.File{Field: "photo", Name: "x", Data: []byte("abcd")}
	for _, tc := range []struct {
		name  string
		files []webtest.File
		valid bool
	}{
		{"omitted", nil, true},
		{"unselected", []webtest.File{blank}, true},
		{"empty file", []webtest.File{{Field: "photo", Name: "x"}}, true},
		{"at limit", []webtest.File{full}, true},
		{"over limit", []webtest.File{{Field: "photo", Name: "x", Data: []byte("abcde")}}, false},
		{"text", []webtest.File{{Field: "photo", Data: []byte("abc")}}, false},
		{"two blanks", []webtest.File{blank, blank}, false},
		{"two files", []webtest.File{full, full}, false},
		{"mixed", []webtest.File{full, blank}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := webtest.Multipart(t, "/?photo=ignored", nil, tc.files...)
			if err := r.ParseMultipartForm(0); err != nil {
				t.Fatal(err)
			}
			defer cleanupForm(t, r.MultipartForm)
			part, ok := web.SingleFile(r, "photo", 4)
			wantFile := tc.valid && len(tc.files) == 1 && tc.files[0].Name != ""
			if ok != tc.valid || (part != nil) != wantFile {
				t.Fatalf("part %v, valid %t", part, ok)
			}
			if part != nil {
				data, err := web.ReadUpload(part)
				if err != nil || data == nil || part.Filename != "x" || !bytes.Equal(data, tc.files[0].Data) {
					t.Fatalf("part %v, data %q, error %v", part, data, err)
				}
			}
		})
	}
}

func TestReadUpload(t *testing.T) {
	if data, err := web.ReadUpload(nil); data != nil || !errtree.Exact(err, http.ErrMissingFile) {
		t.Fatal(data, err)
	}
	for _, memory := range []int64{0, 1024} {
		r := webtest.Multipart(t, "/", nil, webtest.File{Field: "photo", Name: "picture.png", Data: []byte("data")})
		if err := r.ParseMultipartForm(memory); err != nil {
			t.Fatal(err)
		}
		defer cleanupForm(t, r.MultipartForm)
		if _, ok := web.SingleFile(r, "photo", 3); ok {
			t.Fatal("oversized file")
		}
		h, ok := web.SingleFile(r, "photo", 4)
		if !ok || h == nil {
			t.Fatal("file missing")
		}
		for _, size := range []int64{4, 3, 5, 4} {
			h.Size = size
			data, err := web.ReadUpload(h)
			if size == 4 {
				if err != nil || string(data) != "data" {
					t.Fatal(data, err)
				}
			} else if data != nil || err == nil {
				t.Fatal("partial read", data, err)
			}
		}
		if memory == 0 {
			if err := r.MultipartForm.RemoveAll(); err != nil {
				t.Fatal(err)
			}
			if data, err := web.ReadUpload(h); data != nil || err == nil {
				t.Fatal("removed file", data, err)
			}
		}
	}
}

func TestMultipartLimit(t *testing.T) {
	h := web.FormProtection{MaxBytes: 128, MaxMultipartBytes: 2048}.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			testcases.WriteString(t, w, web.Token(r))
			return
		}
		w.WriteHeader(204)
	}))
	first := httptest.NewRecorder()
	h.ServeHTTP(first, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil))
	check := func(r *http.Request, want int) {
		t.Helper()
		r.AddCookie(first.Result().Cookies()[0])
		r.Header.Set("X-CSRF-Token", first.Body.String())
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s: %d, want %d", r.Header.Get("Content-Type"), w.Code, want)
		}
	}
	// The cap covers the whole request, including bytes after the last part.
	for _, size := range []int64{2048, 2049, 8192} {
		r := webtest.Multipart(t, "/", nil, webtest.File{Field: "photo", Name: "a.png"})
		r.Body = io.NopCloser(io.MultiReader(r.Body, strings.NewReader(strings.Repeat(" ", int(size-r.ContentLength)))))
		r.ContentLength = -1
		if size == 2048 {
			check(r, 204)
		} else {
			check(r, 413)
		}
	}
	for _, unknown := range []bool{false, true} {
		for _, n := range []int{512, 4096} {
			r := webtest.Multipart(t, "/", nil, webtest.File{Field: "photo", Name: "a.png", Data: make([]byte, n)})
			if unknown {
				r.ContentLength = -1
			}
			want := 204
			if n > 2048 {
				want = 413
			}
			check(r, want)
		}
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/", bytes.NewReader(make([]byte, 512)))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if unknown {
			r.ContentLength = -1
		}
		check(r, 413)
	}
}

func TestMultipartCleanupFailure(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, dir)
	}
	var reports []error
	ctx := report.WithSubscriber(t.Context(), "capture", func(_ context.Context, e report.Event) {
		reports = append(reports, e.Err)
	})
	slots := web.NewUploadLimit(1)
	r := webtest.Multipart(t, "/", nil, webtest.File{Field: "photo", Name: "a.png", Data: make([]byte, (1<<20)+1)})
	release, halt := slots.Multipart(r.WithContext(ctx), 2<<20, nil)
	if halt != nil {
		t.Fatal("upload rejected")
	}
	// Replace the spooled file with a nonempty directory so removal fails
	// even when the test runner can override directory permissions.
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatal("expected one spooled upload", files, err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, root)
	name := files[0].Name()
	if err := root.Remove(name); err != nil {
		t.Fatal(err)
	}
	if err := root.Mkdir(name, 0700); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile(filepath.Join(name, "marker"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	release()
	var pathErr *os.PathError
	if len(reports) != 1 || !errors.As(reports[0], &pathErr) || filepath.Base(pathErr.Path) != name {
		t.Fatalf("upload cleanup reports %v", reports)
	}
	free, busy := slots.Try()
	if busy != nil {
		t.Fatal("failed cleanup kept the upload slot")
	}
	free()
}

func TestMultipartAdmission(t *testing.T) {
	slots := web.NewUploadLimit(1)
	request := func() *http.Request {
		return webtest.Multipart(t, "/", nil, webtest.File{Field: "photo", Name: "a.png", Data: make([]byte, (1<<20)+1)})
	}
	reject := func(r *http.Request, maxBytes int64, want int) {
		t.Helper()
		release, halt := slots.Multipart(r, maxBytes, web.Head(422))
		if release != nil || halt == nil {
			t.Fatal("unexpected admission")
		}
		w := httptest.NewRecorder()
		if err := halt(w); err != nil || w.Code != want || want == 503 && w.Header().Get("Retry-After") != "1" {
			t.Fatal(w.Code, w.Header(), err)
		}
	}
	r := request()
	reject(r, r.ContentLength-1, 422)
	release, halt := slots.Multipart(r, r.ContentLength, nil)
	if halt != nil {
		t.Fatal("exact limit refused or oversized request consumed its body")
	}
	part, ok := web.SingleFile(r, "photo", 2<<20)
	if !ok || part == nil {
		t.Fatal("missing file")
	}
	next := request()
	reject(next, next.ContentLength, 503)
	release()
	if _, err := web.ReadUpload(part); err == nil {
		t.Fatal("spooled file survived release")
	}
	reject(r, r.ContentLength, 400)
	limit := next.ContentLength
	next.ContentLength = -1
	next.Body = io.NopCloser(io.MultiReader(next.Body, strings.NewReader("x")))
	reject(next, limit, 422)
	part, ok = web.SingleFile(next, "photo", 2<<20)
	if !ok || part == nil {
		t.Fatal("expected overflow after file parsing")
	}
	if _, err := web.ReadUpload(part); err == nil {
		t.Fatal("spooled file survived rejection")
	}
	w := httptest.NewRecorder()
	if release, halt := slots.Multipart(request(), 1, nil); release != nil || halt == nil || halt(w) != nil || w.Code != 413 {
		t.Fatal("missing default rejection for large requests")
	}
	reject(httptest.NewRequestWithContext(t.Context(), "POST", "/", nil), 1024, 400)
	if release, busy := slots.Try(); busy != nil {
		t.Fatal("rejection leaked a slot")
	} else {
		release()
	}
}

func TestSharedUploadLimit(t *testing.T) {
	slots := web.NewUploadLimit(1)
	handler, err := (web.App{Uploads: slots}).Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.Header().Set("Token", web.Token(r))
			return
		}
		if release, busy := slots.Try(); busy == nil {
			release()
			t.Fatal("file processing did not reserve slot")
		}
		w.WriteHeader(204)
	}))
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, handler, "https://shop.example")
	token := client.Get("/", 200).Header().Get("Token")
	send := func(status int) {
		t.Helper()
		r := webtest.Multipart(t, "/", url.Values{"authenticity_token": {token}}, webtest.File{Field: "photo", Name: "photo.jpg"})
		client.Do(r, status)
	}
	release, busy := slots.Try()
	if busy != nil {
		t.Fatal("first upload was rejected")
	}
	send(503)
	release()
	send(204)
	send(204)
}

func TestJSONOrForm(t *testing.T) {
	unprotected := httptest.NewRequestWithContext(t.Context(), "POST", "/", strings.NewReader("{}"))
	unprotected.Header.Set("Content-Type", web.JSON)
	if _, err := web.JSONOrForm(unprotected, ""); err == nil {
		t.Fatal("unbounded JSON body accepted")
	}
	handler := web.FormProtection{MaxBytes: 2048}.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			if _, err := web.JSONOrForm(r, ""); err == nil {
				t.Fatal("unbounded read on GET")
			}
			w.Header().Set("Token", web.Token(r))
			return
		}
		obj, err := web.JSONOrForm(r, "item")
		if err != nil {
			web.Failure(w, r, err)
			return
		}
		if name, err := web.ParamText(obj, "name"); err != nil || name != "tea" {
			t.Fatal("wrong body value", name, err)
		}
		w.WriteHeader(204)
	}))
	client := webtest.New(t, handler, "https://shop.example")
	token := client.Get("/", 200).Header().Get("Token")
	for _, tc := range []struct {
		media, body string
		status      int
	}{
		{web.JSON + "; charset=utf-8", `{"name":"outer","item":{"name":"tea"}}`, 204},
		{"application/x-www-form-urlencoded", "name=tea", 204},
		{"text/plain", "name=tea", 415},
		{web.JSON, `{}`, 400},
		{web.JSON, `{"item":null}`, 400},
		{web.JSON, `{"item":[]}`, 400},
		{web.JSON, `{"item":{"name":"tea","name":"bad"}}`, 400},
		{web.JSON, `{"item":{"name":"tea"}}{}`, 400},
		{web.JSON, strings.Repeat(" ", 2048) + "{}", 413},
	} {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/?name=ignored", strings.NewReader(tc.body))
		r.ContentLength = -1
		r.Header.Set("Content-Type", tc.media)
		r.Header.Set("X-CSRF-Token", token)
		client.Do(r, tc.status)
	}
	r := webtest.Multipart(t, "/", url.Values{"name": {"tea"}})
	r.Header.Set("X-CSRF-Token", token)
	client.Do(r, 204)
}

func TestJSONOrFormEdit(t *testing.T) {
	type item struct {
		Name  string `form:"name"`
		Count int64  `form:"count"`
		Admin bool
	}
	fields := params.Tagged[item]("item").Must()
	handler := web.FormProtection{}.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			w.Header().Set("Token", web.Token(r))
			return
		}
		if r.Header.Get("Content-Type") == web.JSON {
			if _, err := web.Permitted(r, fields); err == nil {
				t.Fatal("form-only action accepted JSON")
			}
		}
		input, err := web.JSONOrForm(r, fields.Root())
		if err != nil {
			t.Fatal(err)
		}
		version, err := web.ParamInt64(input, "version")
		if err != nil || version != 0 {
			t.Fatal(version, err)
		}
		old := item{Name: "old", Count: 7}
		edited, err := web.Edit(input, fields)(old)
		created, createErr := web.Permitted(input, fields)
		if err != nil {
			if createErr == nil || edited != old || created != (item{}) {
				t.Fatal("partial assignment")
			}
			w.WriteHeader(422)
			return
		}
		if createErr != nil || created != (item{Name: "tea"}) || edited != (item{Name: "tea", Count: 7}) {
			t.Fatal(created, edited, createErr)
		}
		w.WriteHeader(204)
	}))
	client := webtest.New(t, handler, "https://shop.example")
	token := client.Get("/", 200).Header().Get("Token")
	for _, tc := range []struct {
		media, body string
		status      int
	}{
		{web.JSON, `{"item":{"name":"tea","version":0,"admin":true}}`, 204},
		{web.JSON, `{"item":{"name":"tea","version":0,"count":"7"}}`, 422},
		{"application/x-www-form-urlencoded", "item[name]=tea&version=0&item[admin]=1", 204},
		{"application/x-www-form-urlencoded", "item[name]=tea&version=0&item[count]=bad", 422},
	} {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/?version=2&item[count]=99", strings.NewReader(tc.body))
		r.Header.Set("Content-Type", tc.media)
		r.Header.Set("X-CSRF-Token", token)
		client.Do(r, tc.status)
	}
	form := url.Values{"version": {"0"}, "item[name]": {"tea"}}
	for key, status := range map[string]int{"photo": 204, "item[name]": 422} {
		r := webtest.Multipart(t, "/", form, webtest.File{Field: key, Name: "photo.png"})
		r.Header.Set("X-CSRF-Token", token)
		client.Do(r, status)
	}
}

func TestParamInt64(t *testing.T) {
	r := httptest.NewRequestWithContext(t.Context(), "POST", "/?version=5", nil)
	for _, values := range [][]string{nil, {"0", "1"}, {" 0"}, {"private"}, {"9223372036854775808"}} {
		r.PostForm = url.Values{"version": values}
		if n, err := web.ParamInt64(r, "version"); err == nil || n != 0 || strings.Contains(err.Error(), "private") {
			t.Fatal(values, n, err)
		}
	}
	r.PostForm = url.Values{"version": {"0"}}
	r.MultipartForm = &multipart.Form{File: map[string][]*multipart.FileHeader{"version": {{Filename: "v"}}}}
	if _, err := web.ParamInt64(r, "version"); err == nil {
		t.Fatal("accepted a file collision")
	}
}

func TestStreamLimits(t *testing.T) {
	for _, bad := range []map[string]int64{{"/imports": 1}, {"GET /imports": 1}, {"POST /imports": 0}} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("accepted %v", bad)
				}
			}()
			web.FormProtection{StreamLimits: bad}.Handler(http.NotFoundHandler())
		}()
	}
	limits := map[string]int64{"POST /shops/{id}/imports": 12, "POST /shops/demo/imports": 6, "POST /files/": 12}
	app := web.FormProtection{MaxBytes: 4, StreamLimits: limits}.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			testcases.WriteString(t, w, web.Token(r))
			return
		}
		if r.Pattern != "" || r.PathValue("id") != "" {
			t.Fatal("limit matcher took over routing")
		}
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			web.Failure(w, r, err)
			return
		}
		w.WriteHeader(204)
	}))
	clear(limits)
	client := webtest.New(t, app, "https://shop.example")
	token := client.Get("/", 200).Body.String()
	const stream = "application/octet-stream"
	const path = "/shops/1/imports"
	for _, tc := range []struct {
		method, path, media string
		size, status        int
	}{
		{"POST", path, stream, 12, 204},
		{"POST", path, stream, 13, 413},
		{"POST", "/shops/demo/imports", stream, 7, 413},
		{"POST", "/shops/1/other", stream, 5, 413},
		{"POST", "/files", stream, 5, 413},
		{"POST", "/files/1", stream, 5, 204},
		{"PUT", path, stream, 5, 413},
		{"POST", path, "application/json", 5, 413},
		{"POST", path, stream + "; charset=utf-8", 5, 413},
	} {
		for _, unknown := range []bool{false, true} {
			r := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, strings.NewReader(strings.Repeat("a", tc.size)))
			r.Header.Set("Content-Type", tc.media)
			r.Header.Set("X-CSRF-Token", token)
			if unknown {
				r.ContentLength = -1
			}
			client.Do(r, tc.status)
		}
	}
}

// Compare the same multipart bytes at the point where a controller
// receives the permitted upload. Rack drops filename="", while net/http
// delivers an empty text value. A named empty file must survive both.
func TestRailsOptionalFile(t *testing.T) {
	type user struct {
		Avatar *multipart.FileHeader `form:"avatar"`
		Name   string                `form:"name"`
	}
	fields := params.Tagged[user]("user").Must()
	old := user{Avatar: &multipart.FileHeader{Filename: "old.png"}}
	const key = "user[avatar]"
	var cases, got bytes.Buffer
	for _, files := range [][]webtest.File{
		nil, {{Field: key}}, {{Field: key, Name: "empty.png"}},
		{{Field: key, Name: "café.png", ContentType: "image/png", Data: []byte{0, 255, 13, 10}}},
	} {
		r := webtest.Multipart(t, "/", url.Values{"user[name]": {"Ada"}, "user[role]": {"owner"}}, files...)
		var raw bytes.Buffer
		r.Body = io.NopCloser(io.TeeReader(r.Body, &raw))
		if err := r.ParseMultipartForm(4096); err != nil {
			t.Fatal(err)
		}
		defer cleanupForm(t, r.MultipartForm)
		next, err := web.Edit(r, fields)(old)
		if err != nil || next.Name != "Ada" || next.Avatar == nil {
			t.Fatal(next, err)
		}
		var upload any
		if next.Avatar != old.Avatar {
			data, err := web.ReadUpload(next.Avatar)
			if err != nil {
				t.Fatal(err)
			}
			upload = []string{next.Avatar.Filename, next.Avatar.Header.Get("Content-Type"), base64.StdEncoding.EncodeToString(data)}
		}
		if err := json.NewEncoder(&got).Encode([]any{next.Name, upload}); err != nil {
			t.Fatal(err)
		}
		if err := json.NewEncoder(&cases).Encode([]any{r.Header.Get("Content-Type"), raw.Bytes()}); err != nil {
			t.Fatal(err)
		}
	}
	const ruby = `
require "action_controller"
require "base64"
require "json"
STDIN.each_line do |line|
  type, body = JSON.parse(line)
  env = Rack::MockRequest.env_for("/", method: "POST", input: Base64.strict_decode64(body), "CONTENT_TYPE" => type)
  params = ActionController::Parameters.new(ActionDispatch::Request.new(env).POST)
  user = params.require(:user).permit(:name, :avatar)
  file = user[:avatar]
  actual = [file.original_filename, file.content_type, Base64.strict_encode64(file.read)] if file
  abort user.inspect if user.key?(:role)
  puts JSON.generate([user[:name], actual])
end
`
	out := testcases.RailsFixture(t, []string{"actionpack", "actionview", "activesupport"}, &cases, "-e", ruby)
	if !bytes.Equal(got.Bytes(), out) {
		t.Fatalf("optional uploads: Rails %s Grail %s", out, got.String())
	}
}

func TestMultipartRejectsBeforeSpooling(t *testing.T) {
	handler := web.FormProtection{MaxBytes: 4 << 20}.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Fatal("invalid upload reached handler")
		}
	}))
	seed := httptest.NewRecorder()
	handler.ServeHTTP(seed, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil))
	var data bytes.Buffer
	parts := multipart.NewWriter(&data)
	if err := parts.WriteField("authenticity_token", "wrong"); err != nil {
		t.Fatal(err)
	}
	file, err := parts.CreateFormFile("file", "file.bin")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = file.Write(make([]byte, 2<<20))
	if err := parts.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), "POST", "/", &data)
	r.AddCookie(seed.Result().Cookies()[0])
	r.Header.Set("Content-Type", parts.FormDataContentType())
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != 403 || data.Len() < 1<<20 || r.MultipartForm != nil {
		t.Fatal(w.Code, data.Len(), r.MultipartForm != nil)
	}
}
