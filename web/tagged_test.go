package web_test

import (
	"mime/multipart"
	"net/url"
	"testing"
	"time"

	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestTaggedEdit(t *testing.T) {
	type item struct {
		Listed   time.Time             `form:"listed" label:"Listed"`
		Quantity *int64                `form:"quantity" label:"Quantity"`
		Photo    *multipart.FileHeader `form:"photo"`
		Name     string                `form:"name" label:"Title"`
		Secret   string                `form:"secret"`
		Owner    int64                 `db:"owner"`
		Active   bool                  `form:"active" label:"Active"`
	}
	selection := params.Tagged[item]("item").WithCheckboxes().Must()
	old := item{Name: "Tea", Secret: "private", Owner: 9, Listed: time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)}
	for _, tc := range []struct {
		name   string
		values url.Values
		file   string
		valid  bool
	}{
		{"checked", url.Values{"item[active]": {"0", "1"}, "item[quantity]": {"42"}, "item[owner]": {"1"}}, "item[photo]", true},
		{"file only", nil, "item[photo]", true},
		{"unselected", url.Values{"item[photo]": {""}, "item[name]": {"Tea"}}, "", true},
		{"missing", nil, "", false},
		{"collision", url.Values{"item[name]": {"Tea"}}, "item[name]", false},
		{"malformed file", url.Values{"item[photo]": {"invalid"}}, "", false},
		{"nested", url.Values{"item[name][]": {"Tea"}}, "item[photo]", false},
		{"duplicate", url.Values{"item[quantity]": {"3", "4"}}, "", false},
		{"checkbox", url.Values{"item[active]": {"1"}}, "", false},
		{"bad fallback", url.Values{"item[active]": {"1", "1"}}, "", false},
		{"redisplay", url.Values{"item[listed]": {"oops"}, "item[name]": {"Coffee"}, "item[quantity]": {"42x"}}, "item[photo]", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var files []webtest.File
			if tc.file != "" {
				files = append(files, webtest.File{Field: tc.file, Name: "photo.png", Data: []byte("photo")})
			}
			r := webtest.Multipart(t, "/items/2?item[name]=forged", tc.values, files...)
			if err := r.ParseMultipartForm(4096); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := r.MultipartForm.RemoveAll(); err != nil {
					t.Error(err)
				}
			}()
			next, err := web.Edit(r, selection)(old)
			if (err == nil) != tc.valid || next.Owner != 9 || next.Name != "Tea" || !tc.valid && next != old {
				t.Fatal(err, next)
			}
			if tc.name == "checked" && (!next.Active || next.Photo == nil || *next.Quantity != 42) {
				t.Fatal(next)
			}
		})
	}
}
