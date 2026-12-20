package web_test

import (
	"context"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/web"
)

func TestRecordForm(t *testing.T) {
	type row struct {
		Name        string `db:"name"`
		LockVersion int64  `db:"lock_version"`
		Count       int32  `db:"count"`
		Admin       bool   `db:"admin"`
	}
	type input struct {
		Name  string `form:"name" label:"Title" control:"textarea"`
		Count int32  `form:"count" label:"Quantity"`
		Admin bool
	}
	bind := web.RecordForm[row, input]("item")
	target := web.Paths("/items").Form(4)
	old := row{Name: "Cup", Count: 2, LockVersion: 5, Admin: true}
	f, in := bind(target, old, nil)
	if f.Version != 5 || f.ID != 4 || in.Admin || in.Count != 2 || len(f.Fields) != 2 || f.Fields[0].Kind != "textarea" || f.Fields[0].Value != "Cup" {
		t.Fatal(f, in)
	}
	r := httptest.NewRequestWithContext(t.Context(), "POST", "/?item[count]=1", nil)
	r.PostForm = url.Values{"item[name]": {"Tea"}, "item[count]": {"3"}, "item[admin]": {"1"}}
	f, in = bind(target, old, r)
	if !f.OK() || in != (input{Name: "Tea", Count: 3}) {
		t.Fatal(f, in)
	}
	if got := web.Text(&f, model.Field[row, string]("name"), "Repeat", ""); got != "Tea" || !f.OK() {
		t.Fatal("permitted field could not be rebound", got, f.Issues)
	}
	for _, name := range []string{"admin", "count"} {
		submitted, _ := bind(target, old, r)
		web.Text(&submitted, model.Field[row, string](name), "Other", "")
		if submitted.OK() || len(submitted.Issues) != 1 || submitted.Issues[0].Code != "unpermitted" {
			t.Fatal("accepted extra field or incorrect binding type", name, submitted.Issues)
		}
	}
	for _, raw := range [][]string{nil, {"3", "4"}, {"bad"}} {
		r.PostForm["item[count]"] = raw
		f, _ = bind(target, old, r)
		if f.OK() || len(f.Issues) != 1 || f.Issues[0].Field != "count" || f.Fields[0].Value != "Tea" {
			t.Fatal(f)
		}
	}
	r.PostForm["item[count]"] = []string{"3"}
	r.MultipartForm = &multipart.Form{File: map[string][]*multipart.FileHeader{"item[count]": {{Filename: "file"}}}}
	f, _ = bind(target, old, r)
	if f.OK() {
		t.Fatal("accepted file for count")
	}
}

func TestRecordFormMismatch(t *testing.T) {
	type row struct {
		Count int32 `db:"count"`
	}
	type input struct {
		Count int32 `form:"count" label:"Count"`
	}
	type ambiguous struct {
		Count  int32 `db:"count"`
		Backup int32 `db:"count"`
	}
	type repeated struct {
		Count  int32 `form:"count" label:"Count"`
		Backup int32 `form:"count" label:"Backup"`
	}
	type invalid struct {
		Count int32 `form:"count" label:"Count" control:"uuid"`
	}
	type badTime struct {
		Count int32 `form:"count" label:"Count" control:"timestamp"`
	}
	type mismatch struct {
		Count string `form:"count" label:"Count"`
	}
	type blank struct {
		Count int32 `form:"" label:"Count"`
	}
	type undeclared struct {
		Count int32
	}
	for name, register := range map[string]func(){
		"mismatched type":   func() { web.RecordForm[row, mismatch]("item") },
		"ambiguous column":  func() { web.RecordForm[ambiguous, input]("item") },
		"repeated field":    func() { web.RecordForm[ambiguous, repeated]("item") },
		"invalid format":    func() { web.RecordForm[row, invalid]("item") },
		"invalid timestamp": func() { web.RecordForm[row, badTime]("item") },
		"invalid scope":     func() { web.RecordForm[row, input]("item[]") },
		"blank name":        func() { web.RecordForm[row, blank]("item") },
		"no fields":         func() { web.RecordForm[row, undeclared]("item") },
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("expected startup validation")
				}
			}()
			register()
		})
	}
}

type editController struct {
	web.Controller
	web.Paths
}

func TestFormPagesJoinedConflict(t *testing.T) {
	stale := errors.New("stale row")
	pages := web.FormPages("products", func(*editController, context.Context, int64) (int, error) { return 0, nil }, func(web.FormTarget, int, *http.Request) (web.Form[int], int) { return web.Form[int]{}, 0 }).WithConflict(stale)
	failure := errors.Join(stale, errors.New("storage unavailable"))
	if response, err := pages.AfterWrite(web.Head(204), failure); !errors.Is(err, failure) || response != nil {
		t.Fatal("conflict masked another error", err)
	}
}

func BenchmarkRecordForm(b *testing.B) {
	type product struct {
		Notes      *string   `db:"notes"`
		DeliveryOn time.Time `db:"delivery_on"`
		Name       string    `db:"name"`
		SKU        string    `db:"sku"`
		Count      int64     `db:"count"`
		Available  bool      `db:"available"`
	}
	type input struct {
		Notes      *string   `form:"notes" label:"Notes" control:"textarea"`
		DeliveryOn time.Time `form:"delivery_on" label:"Delivery on"`
		Name       string    `form:"name" label:"Name"`
		SKU        string    `form:"sku" label:"SKU"`
		Count      int64     `form:"count" label:"Count"`
		Available  bool      `form:"available" label:"Available"`
	}
	fields := web.RecordForm[product, input]("product")
	target := web.Paths("/products").Form(7)
	old := product{Name: "Jug", Count: 8, Notes: new("Old")}
	r := &http.Request{PostForm: url.Values{
		"product[name]": {"Pot"}, "product[count]": {"12"}, "product[sku]": {"P-2"},
		"product[available]": {"0", "1"}, "product[delivery_on]": {"2026-02-20"}, "product[notes]": {""},
	}}
	b.ReportAllocs()
	for b.Loop() {
		f, in := fields(target, old, r)
		if !f.OK() || in.Name != "Pot" || in.Count != 12 || !in.Available || in.Notes != nil || in.DeliveryOn.Day() != 20 {
			b.Fatal(in, f.Issues)
		}
	}
}
