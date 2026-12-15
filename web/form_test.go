package web_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"grail/model"
	"grail/params"
	"grail/web"
)

func TestFields(t *testing.T) {
	type item struct{}
	count := model.Field[item, int32]("count")
	title := model.Field[item, string]("title")
	f := web.NewForm[item]("item", "/items", 7, url.Values{"item[count]": {"7x"}, "item[admin]": {"yes"}})
	web.Integer(&f, count, "Count", 2)
	web.Text(&f, title, "Title", "old")
	if !f.Fields[0].Is("integer") || f.Fields[1].Is("integer") {
		t.Fatal(f.Fields)
	}
	var e model.Errors[item]
	e.Require(title, "", "name required")
	if f.Valid(e) || len(f.Fields) != 2 || f.Fields[0].Value != "7x" || f.Fields[0].Error == "" || f.Fields[1].Error != "name required" || f.Action != "/items/7" {
		t.Fatal(f)
	}
}

func TestScalarFormInput(t *testing.T) {
	type item struct{}
	title := model.Field[item, string]("title")
	count := model.Field[item, int64]("count")
	for _, test := range []struct {
		values []string
		valid  bool
	}{
		{[]string{"0"}, true},
		{[]string{"0", "0"}, false},
		{[]string{"1", "bad"}, false},
		{[]string{"bad", "1"}, false},
		{[]string{"\xff"}, false},
		{[]string{"1\x00"}, false},
	} {
		for _, key := range []string{"item[title]", "item[count]"} {
			v := url.Values{"item[title]": {"Tea"}, "item[count]": {"2"}, "item[ids][]": {"1", "2"}}
			v[key] = test.values
			f := web.NewForm[item]("item", "/items", 0, v)
			web.Text(&f, title, "Title", "")
			web.Integer(&f, count, "Count", 5)
			for range 2 {
				if f.Valid(model.Errors[item]{}) != test.valid {
					t.Fatalf("%s = %q: %+v", key, test.values, f.Fields)
				}
				for _, field := range f.Fields {
					if (field.Error != "") != (field.Name == key && !test.valid) || field.Value != v.Get(field.Name) {
						t.Fatalf("%s = %q: %+v", key, test.values, field)
					}
				}
			}
		}
	}
}

func TestValidationSummary(t *testing.T) {
	type item struct{}
	name := model.Field[item, string]("name")
	count := model.Field[item, int32]("count")
	hidden := model.Field[item, string]("account")
	f := web.NewForm[item]("item", "/items", 0, url.Values{"item[count]": {"bad"}})
	web.Text(&f, name, "Name", "")
	web.Integer(&f, count, "Count", 0)
	var e model.Errors[item]
	e.AddBase("closed", "Store <closed>")
	e.Add(hidden, "Check account.")
	e.Add(name, "Missing.")
	e.Add(name, "Too short.")
	e.Add(count, "Must be positive.")
	for range 2 {
		if f.Valid(e) {
			t.Fatal("accepted invalid form")
		}
	}
	var body bytes.Buffer
	if err := web.Templates().ExecuteTemplate(&body, "fields", f); err != nil {
		t.Fatal(err)
	}
	html := body.String()
	for _, want := range []string{"Store &lt;closed&gt;", "account: Check account.", "Missing. Too short.", "Enter a whole number.", `value="bad"`} {
		if strings.Count(html, want) != 1 {
			t.Errorf("expected one %q in %s", want, html)
		}
	}
	if strings.Contains(html, "Must be positive.") {
		t.Fatal(html)
	}
	if f.Valid(model.Errors[item]{}) || len(f.Summary) != 0 || f.Fields[0].Error != "" || f.Fields[1].Error == "" {
		t.Fatal(f)
	}
}

func TestInt64Form(t *testing.T) {
	type item struct{}
	count := model.Field[item, int64]("count")
	for _, raw := range []string{"9223372036854775807", "9223372036854775808"} {
		f := web.NewForm[item]("item", "/items", 0, url.Values{"item[count]": {raw}})
		n := web.Integer(&f, count, "Count", 0)
		var errs model.Errors[item]
		valid := f.Valid(errs)
		if f.Fields[0].Value != raw || valid != (raw == "9223372036854775807") || valid && n != 9223372036854775807 {
			t.Fatal(raw, n, f)
		}
	}
}

func TestBoundForm(t *testing.T) {
	type item struct {
		Title  string `db:"title"`
		Count  int32  `db:"count"`
		Secret string `db:"secret"`
	}
	title := model.Field[item, string]("title")
	count := model.Field[item, int32]("count")
	secret := model.Field[item, string]("secret")
	edit := params.Permit(title, count).WithRoot("edit")
	old := item{"Tea", 8, "stored secret"}
	for _, titles := range [][]string{nil, {""}, {"<Coffee>"}, {"a", "b"}, {"a\x00"}, {"\xff"}} {
		for _, counts := range [][]string{nil, {"0"}, {" -3 "}, {"2147483647"}, {"2147483648"}, {"2x"}, {"1", "2"}} {
			values := url.Values{"edit[title]": titles, "edit[count]": counts, "edit[secret]": {"submitted secret"}}
			row, err := edit.Apply(old, values)
			f := web.Bind(edit, "/items", 7, values)
			got := web.Text(&f, title, "Title", old.Title)
			n := web.Integer(&f, count, "Count", old.Count)
			valid := f.Valid(model.Errors[item]{})
			if (err != nil && row != old) || row.Secret != old.Secret || valid != (err == nil && counts != nil) {
				t.Fatalf("%q %q: row=%+v err=%v form=%+v", titles, counts, row, err, f)
			}
			if valid && (n != row.Count || titles != nil && got != row.Title || titles == nil && (got != "" || row.Title != old.Title)) {
				t.Fatalf("%q %q: %q %d %+v", titles, counts, got, n, row)
			}
			if f.Fields[0].Name != "edit[title]" || f.Fields[0].ID != "edit-title" || f.Fields[1].Value != values.Get("edit[count]") {
				t.Fatal(f.Fields)
			}
		}
	}
	for _, values := range []url.Values{nil, {"edit[secret]": {"submitted secret"}}} {
		f := web.Bind(edit, "/items", 7, values)
		if web.Text(&f, secret, "Secret", old.Secret) != "" || len(f.Fields) != 0 || f.Valid(model.Errors[item]{}) || len(f.Summary) != 1 {
			t.Fatal("unselected control disclosed data or passed validation")
		}
	}
	broken := web.Bind(params.Permit(title, title), "/items", 0, nil)
	if web.Text(&broken, title, "Title", old.Title) != "" || broken.Valid(model.Errors[item]{}) {
		t.Fatal("invalid selection exposed an earlier field")
	}
}

func TestControllerSubmissions(t *testing.T) {
	h := web.Forms(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := web.Controller{Request: r}
		for _, id := range []int64{0, 7} {
			f := web.NewForm[struct{}]("item", "/items", id, nil)
			submission, err := c.Forms().Submission(f.Action, f.Method())
			if err != nil {
				t.Fatal(err)
			}
			hidden := string(submission.Hidden)
			if submission.Method != "post" || !strings.Contains(hidden, "authenticity_token") || strings.Contains(hidden, `name="_method"`) != (id != 0) || strings.Contains(hidden, `value="PATCH"`) != (id != 0) {
				t.Fatal(submission)
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/items", nil))
	if w.Code != http.StatusNoContent {
		t.Fatal(w.Code)
	}
}
