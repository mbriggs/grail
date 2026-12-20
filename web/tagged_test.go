package web_test

import (
	"mime/multipart"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/mbriggs/grail/model"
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
	// Visible controls follow declaration order, skipping file and hidden fields.
	const listedIndex, quantityIndex, nameIndex, activeIndex = 0, 1, 2, 3
	edit := web.TaggedForm[item]("item")
	old := item{Name: "Tea", Secret: "private", Owner: 9, Listed: time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)}
	f, got := edit(nil, "/items", 2, old)
	var empty model.Errors[item]
	if got != old || !f.Valid(empty) || f.Action != "/items/2" || len(f.Fields) != 4 || f.Fields[nameIndex].Value != "Tea" || f.Fields[quantityIndex].Value != "" || f.Fields[quantityIndex].Kind != "integer" || f.Fields[listedIndex].Value != "2026-12-17" {
		t.Fatal(f)
	}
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
			form, next := edit(r, "/items", 2, old)
			if form.Valid(empty) != tc.valid || next.Owner != 9 || next.Name != "Tea" || !tc.valid && next != old || len(form.Fields) != 4 {
				t.Fatal(form, next)
			}
			if tc.name == "checked" && (!next.Active || !form.Fields[activeIndex].Checked || next.Photo == nil || *next.Quantity != 42) {
				t.Fatal(next)
			}
			if tc.name == "bad fallback" && form.Fields[activeIndex].Checked {
				t.Error("invalid pair redisplayed as checked")
			}
			if tc.name == "redisplay" {
				var domain model.Errors[item]
				domain.Add(model.Field[item, int64]("quantity"), "duplicate error")
				domain.Add(model.Field[item, string]("name"), "taken")
				if form.Valid(domain) || len(form.Issues) != 3 || form.Fields[nameIndex].Value != "Coffee" || form.Fields[nameIndex].Error != "taken" || form.Fields[quantityIndex].Value != "42x" || form.Fields[listedIndex].Kind != "text" || form.Fields[listedIndex].Value != "oops" {
					t.Fatal(form)
				}
			}
		})
	}
}

func TestTaggedControls(t *testing.T) {
	type edit struct {
		Date     *time.Time `form:"date" label:"Date"`
		Active   *bool      `form:"active" label:"Active"`
		Password string     `form:"password"`
		Price    int32      `form:"price" label:"Price"`
	}
	const dateIndex, activeIndex, priceIndex = 0, 1, 2
	bind := web.TaggedForm[edit]("edit")
	active := true
	old := edit{Price: 24, Active: &active}
	f, _ := bind(nil, "/items", 0, old)
	if len(f.Fields) != 3 || f.Fields[priceIndex].Value != "24" || f.Fields[dateIndex].Kind != "date" || f.Fields[dateIndex].Value != "" || !f.Fields[activeIndex].Checked {
		t.Fatal(f)
	}
	r := &http.Request{PostForm: url.Values{"edit[active]": {"0"}, "edit[password]": {"hidden"}}}
	f, next := bind(r, "/items", 0, old)
	if !f.Valid(model.Errors[edit]{}) || len(f.Fields) != 3 || next.Password != "hidden" || *next.Active || !active || f.Fields[activeIndex].Checked || f.Fields[priceIndex].Value != "24" {
		t.Fatal(f)
	}
}

func TestTaggedControlDefinition(t *testing.T) {
	type bad struct {
		ReadOnly string `label:"Should not grant access"`
		Name     string `form:"name"`
	}
	defer func() {
		if recover() == nil {
			t.Fatal("label without permission accepted")
		}
	}()
	web.TaggedForm[bad]("edit")
}
