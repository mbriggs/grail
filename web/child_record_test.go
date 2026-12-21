package web_test

import (
	"errors"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/web"
)

type childItem struct {
	Limit    *int32 `db:"limit"`
	Name     string `db:"name"`
	ID       int64  `db:"id"`
	ParentID int64  `db:"parent_id"`
	Active   bool   `db:"active"`
}

type childInput struct {
	Limit  *int32 `form:"limit" label:"Limit"`
	Name   string `form:"name" label:"Name"`
	Active bool   `form:"active" label:"Active"`
}

func (in *childInput) Validate() model.Errors[childItem] {
	var issues model.Errors[childItem]
	in.Name = strings.TrimSpace(in.Name)
	issues.Require(model.Field[childItem, string]("name"), in.Name, "Enter a name.")
	if in.Limit != nil && *in.Limit < 1 {
		issues.Add(model.Field[childItem, int32]("limit"), "Enter a positive limit.")
	}
	return issues
}

func TestChildRecordForm(t *testing.T) {
	type parent struct{}
	forms := web.ChildRecordForm[childItem, childInput](web.ChildOptions{Name: "items", Limit: 5, Remove: "Remove item"})
	limit := int32(8)
	old := []childItem{{ID: 7, Name: "tea", Limit: &limit, Active: true}, {ID: 8, Name: "coffee"}}
	var issues model.Errors[parent]
	rows, err := forms.Parse("shop[items]", old, nil, &issues)
	if err != nil || len(rows) != 2 || rows[0].Changed || rows[0].Input.Limit == &limit || *rows[0].Input.Limit != limit || rows[0].Form.Fields[3].Label != "Remove item" {
		t.Fatal(err, rows)
	}
	req := &http.Request{PostForm: url.Values{
		"shop[items][1][active]": {"0"},
		"shop[items][1][name]":   {" "},
		"shop[items][3][id]":     {"8"},
		"shop[items][3][name]":   {""},
		"shop[items][3][limit]":  {"a"},
		"shop[items][3][active]": {"0", "1"},
		"shop[items][7][id]":     {"7"},
		"shop[items][7][name]":   {" tea "},
	}}
	rows, err = forms.Parse("shop[items]", old, req, &issues)
	if err != nil || len(rows) != 2 || rows[0].Changed || rows[0].Input.Name != "tea" || !rows[0].Input.Active || *rows[0].Input.Limit != limit {
		t.Fatal(err, rows)
	}
	if !rows[1].Changed || !rows[1].Input.Active || !rows[1].Form.Fields[2].Checked || rows[1].Form.Fields[0].Value != "a" || issues.Len() != 2 || issues.First("items[1].limit") == "" || issues.First("items[1].name") != "Enter a name." {
		t.Fatal(issues, rows[1])
	}
	issues = model.Errors[parent]{}
	req.PostForm.Set("shop[items][7][limit]", "")
	req.PostForm.Set("shop[items][7][active]", "0")
	req.PostForm["shop[items][3][_destroy]"] = []string{"0", "1"}
	rows, err = forms.Parse("shop[items]", old, req, &issues)
	if err != nil || issues.Err() != nil || !rows[0].Changed || rows[0].Input.Limit != nil || rows[0].Input.Active || !rows[1].Remove || !rows[1].Changed {
		t.Fatal(err, issues, rows)
	}
	req.PostForm.Del("shop[items][3][_destroy]")
	submitted, err := forms.Rows().Parse("shop[items]", req.PostForm)
	if err != nil {
		t.Fatal(err)
	}
	rows, err = forms.Bind("shop[items]", old, submitted, true, &issues)
	if err != nil || issues.Err() != nil || rows[0].Changed || rows[1].Changed {
		t.Fatal(err, issues, rows)
	}
}

func TestChildRecordControls(t *testing.T) {
	forms := web.ChildRecordForm[childItem, childInput](web.ChildOptions{Name: "items", Limit: 1})
	var issues model.Errors[struct{}]
	submitted := []params.IndexedRow{{Values: url.Values{"id": {"1"}, "_destroy": {"1"}}}}
	if _, err := forms.Bind("items", []childItem{{ID: 1}}, submitted, false, &issues); !errors.Is(err, params.ErrIndexed) {
		t.Fatal("accepted a delete with no removal control", err)
	}
	for _, name := range []string{"parent_id", "_destroy", "unknown"} {
		req := &http.Request{PostForm: url.Values{"items[1][" + name + "]": {"1"}}}
		if _, err := forms.Parse("items", nil, req, &issues); !errors.Is(err, params.ErrIndexed) {
			t.Error(name, err)
		}
	}
	req := &http.Request{MultipartForm: &multipart.Form{File: map[string][]*multipart.FileHeader{"items[0][name]": {{}}}}}
	if _, err := forms.Parse("items", nil, req, &issues); !errors.Is(err, params.ErrIndexed) {
		t.Error(err)
	}
	req = &http.Request{PostForm: url.Values{"items[0][name]": {"0", "1"}, "items[0][active]": {"0"}, "items[0][limit]": {""}}}
	rows, err := forms.Parse("items", nil, req, &issues)
	if err != nil || len(rows) != 1 || issues.First("items[0].name") != "Submit only one value." {
		t.Fatal(rows, issues, err)
	}
}

func TestChildRecordDefinition(t *testing.T) {
	for _, options := range []web.ChildOptions{
		{Name: "items"},
		{Name: "items[]", Limit: 5},
		{Name: "items", Limit: 5, Nested: map[string]params.Indexed{"name": {Limit: 1}}},
		{Name: "items", Limit: 5, Nested: map[string]params.Indexed{"id": {Limit: 1}}},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("accepted %#v", options)
				}
			}()
			web.ChildRecordForm[childItem, childInput](options)
		}()
	}
}

type childWithStringID struct {
	ID   string `db:"id"`
	Name string `db:"name"`
}

type childIDInput struct {
	ID int64 `form:"id" label:"ID"`
}

func (*childIDInput) Validate() model.Errors[childItem] { return model.Errors[childItem]{} }

type childNameInput struct {
	Name string `form:"name" label:"Name"`
}

func (*childNameInput) Validate() model.Errors[childWithStringID] {
	return model.Errors[childWithStringID]{}
}

func TestChildIdentityDefinition(t *testing.T) {
	options := web.ChildOptions{Name: "items", Limit: 5}
	for want, register := range map[string]func(){
		"web: reserved child field id":                  func() { web.ChildRecordForm[childItem, childIDInput](options) },
		"web: child forms require an integer ID column": func() { web.ChildRecordForm[childWithStringID, childNameInput](options) },
	} {
		t.Run(want, func(t *testing.T) {
			defer func() {
				if got := recover(); got != want {
					t.Fatalf("startup validation returned %v, want %s", got, want)
				}
			}()
			register()
		})
	}
}
