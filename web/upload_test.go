package web_test

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/web"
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

func TestMultipartControls(t *testing.T) {
	type product struct{}
	const active = model.Field[product, bool]("active")
	const name = model.Field[product, string]("name")
	submitted := url.Values{"product[active]": {"0", "1"}, "product[name]": {"Tea"}}
	for _, key := range []string{"", "product[active]", "product[name]", "photo"} {
		f := web.NewForm[product]("product", "/products", 0, submitted)
		web.Checkbox(&f, active, "Active", false)
		web.Text(&f, name, "Name", "")
		var parts *multipart.Form
		if key != "" {
			parts = &multipart.Form{File: map[string][]*multipart.FileHeader{key: {{Filename: "notes"}}}}
		}
		f.CheckMultipart(parts)
		for range 2 {
			if f.Valid(model.Errors[product]{}) != (key == "" || key == "photo") {
				t.Fatal(key, f)
			}
			if (key == "product[active]" || key == "product[name]") && (len(f.Issues) != 1 || f.Issues[0].Code != "unexpected_file") {
				t.Fatal(key, f.Issues)
			}
			for _, field := range f.Fields {
				if (field.Error != "") != (field.Name == key) {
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
		flags             []string
		file              string
		full, partial, on bool
	}{
		{[]string{"0", "1"}, "photo", true, true, true},
		{[]string{"0"}, "", true, true, false},
		{nil, "", false, true, true},
		{[]string{"1", "0"}, "", false, false, false},
		{[]string{"0", "1"}, "item[name]", false, false, false},
		{[]string{"0"}, "item[active]", false, false, false},
		{nil, "item[active]", false, false, false},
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
		r := httptest.NewRequest("POST", "/?item[active]=0", &body)
		r.Header.Set("Content-Type", parts.FormDataContentType())
		if err := r.ParseMultipartForm(1024); err != nil {
			t.Fatal(err)
		}
		defer r.MultipartForm.RemoveAll()
		f := web.Bind(selection, "/items", 1, r.PostForm)
		title := web.Text(&f, name, "Name", old.Name)
		flag := web.Checkbox(&f, active, "Active", old.Active)
		f.CheckMultipart(r.MultipartForm)
		got, err := selection.ApplyMultipart(old, r.MultipartForm)
		if edited, editErr := web.FormEdit(r, selection)(old); edited != got || (editErr == nil) != (err == nil) {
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
