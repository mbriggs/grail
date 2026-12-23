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
	type emailInput struct {
		Name string `form:"name" label:"Email" control:"email"`
	}
	email := web.RecordForm[row, emailInput]("item")
	form, values := email(web.Paths("/items").Form(1), row{Name: "a@example.com"}, nil)
	if len(form.Fields) != 1 || form.Fields[0].Kind != "email" || values.Name != "a@example.com" {
		t.Fatal(form, values)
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
	if len(f.Fields) != 2 || f.Fields[0].Name != "item[name]" || f.Fields[1].Name != "item[count]" {
		t.Fatal("rendered controls outside declared fields", f.Fields)
	}
	if _, err := f.Field("admin"); err == nil {
		t.Fatal("exposed an unbound field")
	}
	for _, raw := range [][]string{nil, {"3", "4"}, {"bad"}} {
		r.PostForm["item[count]"] = raw
		f, _ = bind(target, old, r)
		if f.OK() || len(f.Issues) != 1 || f.Issues[0].Field != "count" || f.Fields[0].Value != "Tea" {
			t.Fatal(f)
		}
	}
	count, err := f.Field("count")
	if err != nil || count.Value != "bad" || count.Error == "" {
		t.Fatal(count, err)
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
	type badText struct {
		Count int32 `form:"count" label:"Count" control:"textarea"`
	}
	type unknown struct {
		Count int32 `form:"count" label:"Count" control:"missing"`
	}
	type unlabelled struct {
		Count int32 `form:"count"`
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
	for name, tc := range map[string]struct {
		register func()
		want     string
	}{
		"mismatched type":   {func() { web.RecordForm[row, mismatch]("item") }, "record field mismatch for count: the input has Count string but the record has Count int32"},
		"ambiguous column":  {func() { web.RecordForm[ambiguous, input]("item") }, "record field mismatch for count: the record needs exactly one exported field tagged db:\"count\""},
		"repeated field":    {func() { web.RecordForm[row, repeated]("item") }, "duplicate record field count"},
		"invalid format":    {func() { web.RecordForm[row, invalid]("item") }, "invalid format uuid"},
		"invalid timestamp": {func() { web.RecordForm[row, badTime]("item") }, "expected time.Time"},
		"invalid textarea":  {func() { web.RecordForm[row, badText]("item") }, "invalid control for count"},
		"unknown control":   {func() { web.RecordForm[row, unknown]("item") }, "invalid control for count"},
		"missing label":     {func() { web.RecordForm[row, unlabelled]("item") }, "missing label for count"},
		"invalid scope":     {func() { web.RecordForm[row, input]("item[]") }, "invalid record form"},
		"invalid index":     {func() { web.RecordForm[row, input]("shop[items][01]") }, "invalid record form"},
		"trailing field":    {func() { web.RecordForm[row, input]("shop[items][1][x]") }, "invalid record form"},
		"blank name":        {func() { web.RecordForm[row, blank]("item") }, "invalid record field Count"},
		"no fields":         {func() { web.RecordForm[row, undeclared]("item") }, "no record fields"},
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if got := recover(); got != "web: "+tc.want {
					t.Fatalf("startup validation returned %v, want web: %s", got, tc.want)
				}
			}()
			tc.register()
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

func TestMatchedSlotForm(t *testing.T) {
	type slot struct {
		Name string `db:"name" form:"name" label:"Name"`
	}
	bind := web.RecordForm[slot, slot]("shop[items][3]")
	r := formRequest(url.Values{"shop[items][3][name]": {"Tea"}, "shop[items][2][name]": {"Coffee"}})
	f, input := bind(web.FormTarget{}, slot{}, r)
	if !f.OK() || input.Name != "Tea" || f.Fields[0].Name != "shop[items][3][name]" {
		t.Fatal(input, f)
	}
}

func TestFormRetainsLocalizerAfterValidation(t *testing.T) {
	type item struct {
		Count int `db:"count" form:"count" label:"Count"`
	}
	f, _ := web.RecordForm[item, item]("item")(web.FormTarget{}, item{}, formRequest(url.Values{"item[count]": {"bad"}}))
	if f.OK() {
		t.Fatal("invalid count")
	}
	f.Localize(func(issue model.Issue) string { return "translated " + issue.Field })
	var issues model.Errors[item]
	issues.AddBase("invalid", "original")
	f.AddErrors(issues)
	if f.OK() || f.Fields[0].Error != "translated count" || len(f.Summary) != 1 || f.Summary[0] != "translated " {
		t.Fatal(f.Fields, f.Summary)
	}
	f.Localize(nil)
	if f.Fields[0].Error == "translated count" || f.Summary[0] != "original" {
		t.Fatal(f.Fields, f.Summary)
	}
}

func TestFormIntegerWhitespace(t *testing.T) {
	n, err := web.ParamInt64(formRequest(url.Values{"n": {" -32 "}}), "n")
	if err != nil || n != -32 {
		t.Fatal(n, err)
	}
}
