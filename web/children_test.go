package web_test

import (
	"errors"
	"mime/multipart"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/web"
)

func TestChildForms(t *testing.T) {
	type item struct {
		Name string
		ID   int64
	}
	items := web.ChildForms[item]{Checkboxes: []string{"active"}, ID: func(v item) int64 { return v.ID }, Rows: params.Indexed{Limit: 3, Fields: []string{"id", "_destroy", "name", "active"}}}
	values := url.Values{"items[0][active]": {"0"}, "items[1][active]": {"0", "1"}, "items[2][name]": {"0"}}
	if rows, err := items.Parse("items", nil, values); err != nil || len(rows) != 2 || rows[0].Submitted.Position != 1 || rows[1].Submitted.Position != 2 {
		t.Fatal(rows, err)
	}
	old := []item{{ID: 7, Name: "tea"}, {ID: 5, Name: "coffee"}}
	parsed, bindErr := items.Parse("items", old, url.Values{
		"items[1][name]": {"milk"},
		"items[3][id]":   {"7"},
	})
	if bindErr != nil || len(parsed) != 3 || parsed[0].Existing() == nil || *parsed[0].Existing() != old[0] || parsed[2].Existing() != nil {
		t.Fatal(parsed, bindErr)
	}
	if _, parseErr := items.Parse("items", old, url.Values{"items[1][unknown]": {"milk"}}); !errors.Is(parseErr, params.ErrIndexed) {
		t.Fatal(parseErr)
	}
	bind := func(v url.Values, removed bool) ([]web.Child[item], error) {
		rows, err := items.Rows.Parse("items", v)
		if err != nil {
			return nil, err
		}
		return items.Bind("items", old, rows, removed)
	}
	rows, err := bind(url.Values{"items[10][id]": {"7"}, "items[2][name]": {" "}, "items[12][id]": {"5"}, "items[12][_destroy]": {"0", "1"}, "items[12][name]": {"ignored"}}, false)
	if err != nil || len(rows) != 2 || rows[0].Submitted.Position != 1 || rows[1].Scope != "items[1]" {
		t.Fatal(rows, err)
	}
	for i := range rows {
		r := &rows[i]
		name := web.Text(&r.Form, model.Field[item, string]("name"), "Name", r.Original.Name)
		r.Removal("Remove")
		if name != old[i].Name || r.Remove != (i == 1) || r.Form.Fields[1].Checked != r.Remove || !r.Form.OK() {
			t.Fatal(r)
		}
	}
	for _, checked := range []bool{false, true} {
		v := url.Values{"items[1][id]": {"7"}, "items[1][active]": {"0"}}
		if checked {
			v.Add("items[1][active]", "1")
		}
		rows, err := bind(v, false)
		if err != nil {
			t.Fatal(err)
		}
		form := &rows[0].Form
		if got := web.Checkbox(form, model.Field[item, bool]("active"), "Active", !checked); got != checked || !form.OK() {
			t.Fatal(got, form)
		}
	}
	for _, removed := range []bool{false, true} {
		if _, err := bind(url.Values{"items[0][id]": {"8"}, "items[0][_destroy]": {"1"}}, removed); !errors.Is(err, params.ErrRowConflict) {
			t.Fatal(removed, err)
		}
	}
	for _, v := range []url.Values{
		{"items[0][id]": {"5"}, "items[2][id]": {"5"}},
		{"items[0][active]": {"1", "0"}},
		{"items[0][active]": {"0", "1", "1"}},
		{"items[0][_destroy]": {"1", "0"}},
		{"items[0][name]": {"one", "two"}},
	} {
		if _, err := bind(v, true); !errors.Is(err, params.ErrIndexed) {
			t.Fatal(v, err)
		}
	}
}

func TestIndexedFailure(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
	}{
		{params.ErrIndexed, 400},
		{params.ErrRowConflict, 409},
		{errors.Join(params.ErrIndexed, errors.New("cleanup")), 500},
		{errors.Join(params.ErrRowConflict, errors.New("cleanup")), 500},
	} {
		w := httptest.NewRecorder()
		web.Failure(w, httptest.NewRequestWithContext(t.Context(), "POST", "/", nil), tc.err)
		if w.Code != tc.status {
			t.Errorf("%v: got %d, want %d", tc.err, w.Code, tc.status)
		}
	}
}

func TestTextValues(t *testing.T) {
	r := httptest.NewRequestWithContext(t.Context(), "POST", "/?item=outside", nil)
	r.MultipartForm = &multipart.Form{
		Value: map[string][]string{"item[name]": {"tea"}},
		File:  map[string][]*multipart.FileHeader{"items[0][photo]": {{}}},
	}
	if v, err := web.TextValues(r, "item"); err != nil || v.Has("item") || v.Get("item[name]") != "tea" {
		t.Fatal(v, err)
	}
	for _, key := range []string{"item", "item[name]", "item[rows][1][active]"} {
		r.MultipartForm.File[key] = []*multipart.FileHeader{{}}
		if _, err := web.TextValues(r, "item"); !errors.Is(err, params.ErrIndexed) {
			t.Error(key, err)
		}
		delete(r.MultipartForm.File, key)
	}
}
