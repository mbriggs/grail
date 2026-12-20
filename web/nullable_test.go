package web_test

import (
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/mbriggs/grail/web"
)

func TestNullableRecordForm(t *testing.T) {
	type item struct {
		Notes    *string    `db:"notes"`
		Limit    *int32     `db:"limit"`
		Date     *time.Time `db:"date"`
		Price    float64    `db:"price"`
		Quantity int        `db:"quantity"`
		Active   *bool      `db:"active"`
	}
	type input struct {
		Notes    *string    `form:"notes" label:"Notes" control:"textarea"`
		Limit    *int32     `form:"limit" label:"Limit"`
		Date     *time.Time `form:"date" label:"Date"`
		Price    float64    `form:"price" label:"Price"`
		Quantity int        `form:"quantity" label:"Quantity"`
		Active   *bool      `form:"active" label:"Active"`
	}
	bind := web.RecordForm[item, input]("item")
	target := web.Paths("/items").Form(2)
	old := item{Notes: new("one"), Limit: new(int32(4)), Price: 2.5, Active: new(false)}
	f, v := bind(target, old, nil)
	if f.Fields[0].Kind != "textarea" || f.Fields[1].Value != "4" || f.Fields[2].Value != "" || f.Fields[3].Value != "2.5" || f.Fields[5].Value != "false" || v.Limit == old.Limit {
		t.Fatal(f, v)
	}
	r := httptest.NewRequestWithContext(t.Context(), "POST", "/", nil)
	r.PostForm = url.Values{"item[notes]": {""}, "item[limit]": {""}, "item[date]": {"2024-02-29"}, "item[price]": {"3.25"}, "item[quantity]": {"7"}, "item[active]": {""}}
	f, v = bind(target, old, r)
	if !f.OK() || v.Notes != nil || v.Limit != nil || v.Date == nil || v.Date.Day() != 29 || v.Price != 3.25 || v.Quantity != 7 || v.Active != nil || *old.Limit != 4 {
		t.Fatal(f, v)
	}
	for key, values := range map[string][]string{"price": {"NaN"}, "limit": {"2147483648"}, "date": {"bad"}, "notes": {"", ""}, "active": nil, "quantity": {"3.5"}} {
		r.PostForm["item["+key+"]"] = values
	}
	f, _ = bind(target, old, r)
	if f.OK() || len(f.Issues) != 6 || f.Fields[2].Kind != "text" || f.Fields[3].Value != "NaN" {
		t.Fatal(f)
	}
}
