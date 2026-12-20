package web_test

import (
	"errors"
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
	items := web.ChildForms[item]{ID: func(v item) int64 { return v.ID }, Rows: params.Indexed{Limit: 3, Fields: []string{"id", "_destroy", "name"}}}
	old := []item{{ID: 7, Name: "tea"}, {ID: 5, Name: "coffee"}}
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
	for _, v := range []url.Values{
		{"items[0][id]": {"5"}, "items[2][id]": {"5"}},
		{"items[0][id]": {"8"}, "items[0][_destroy]": {"1"}},
		{"items[0][_destroy]": {"1", "0"}},
		{"items[0][name]": {"one", "two"}},
	} {
		if _, err := bind(v, true); !errors.Is(err, params.ErrIndexed) {
			t.Fatal(v, err)
		}
	}
}
