package web_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/web"
)

func TestSelectRedisplay(t *testing.T) {
	type item struct {
		CategoryID int64 `db:"category_id"`
	}
	type input struct {
		CategoryID int64 `form:"category_id" label:"Category"`
	}
	category := model.Field[item, int64]("category_id")
	fields := web.RecordForm[item, input]("item")
	choices := []web.Option{{Value: "1", Label: "Tea & coffee"}, {Value: "2", Label: "Fruit"}}
	for _, tc := range []struct{ value, want string }{
		{"1", `<option value="1" selected>Tea &amp; coffee</option>`},
		{"3", `<option value="3" selected>3</option>`},
		{"<bad>", `<option value="&lt;bad&gt;" selected>&lt;bad&gt;</option>`},
	} {
		f, _ := fields(web.Paths("/items").Form(9), item{CategoryID: 2}, &http.Request{PostForm: url.Values{"item[category_id]": {tc.value}}})
		f.OK()
		if err := f.Select(category, choices); err != nil {
			t.Fatal(err)
		}
		field, err := f.Field("category_id")
		if err != nil {
			t.Fatal(err)
		}
		html, err := field.Control()
		body := string(html)
		if err != nil || !strings.Contains(body, tc.want) || strings.Count(body, " selected") != 1 || !strings.Contains(body, `name="item[category_id]"`) {
			t.Fatal(body, err)
		}
		if tc.value == "<bad>" && !strings.Contains(body, `aria-describedby="item-category_id-error"`) {
			t.Fatal(body)
		}
	}
	f, _ := fields(web.Paths("/items").Form(0), item{}, nil)
	if err := f.Select(model.Field[item, int64]("unknown"), choices); err == nil {
		t.Fatal("accepted unbound field")
	}
	if err := f.Select(category, []web.Option{{Value: "1"}, {Value: "1"}}); err == nil {
		t.Fatal("accepted duplicate values")
	}
	if err := f.Select(category, []web.Option{{Value: "0", Label: "Zero"}}); err != nil {
		t.Fatal(err)
	}
	zero, err := f.Fields[0].Control()
	if err != nil || !strings.Contains(string(zero), `<option value="0" selected>Zero</option>`) {
		t.Fatal(zero, err)
	}
	if err = f.Select(category, nil); err != nil {
		t.Fatal(err)
	}
	html, err := f.Fields[0].Control()
	if err != nil || strings.Contains(string(html), `value="0"`) || !strings.Contains(string(html), `<option value="" selected>`) {
		t.Fatal(html, err)
	}
}

func TestSelectOwnsChoices(t *testing.T) {
	type item struct {
		CategoryID int64 `db:"category_id" form:"category_id" label:"Category"`
	}
	fields := web.RecordForm[item, item]("item")
	choices := []web.Option{{Value: "1", Label: "Tea"}}
	f, _ := fields(web.Paths("/items").Form(9), item{CategoryID: 1}, nil)
	if err := f.Select(model.Field[item, int64]("category_id"), choices); err != nil {
		t.Fatal(err)
	}
	choices[0] = web.Option{Value: "2", Label: "Coffee"}
	got, err := f.Fields[0].Control()
	if err != nil || !strings.Contains(string(got), `<option value="1" selected>Tea</option>`) {
		t.Fatal(got, err)
	}
}
