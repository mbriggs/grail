package web_test

import (
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/web"
)

// tableRow is what the page edits, not a record: prices as text, and a cell for each option.
type tableRow struct {
	ID    int32
	Name  string `form:"name" label:"Name"`
	Price string `form:"price" label:"Price"`
	Sold  bool   `form:"sold" label:"Sold"`
	Cells []tableCell
	kept  string
}

type tableCell struct {
	ID    int32
	Value string `form:"value" label:"Value"`
}

var (
	cellForms = web.ChildRecordForm[tableCell, tableCell](web.ChildOptions{Name: "cells", Limit: 3, EditOnly: true})
	rowForms  = web.ChildRecordForm[tableRow, tableRow](web.ChildOptions{Name: "rows", Limit: 5, EditOnly: true, Nested: map[string]params.Indexed{"cells": cellForms.Rows()}})
	newRows   = web.ChildRecordForm[tableRow, tableRow](web.ChildOptions{Name: "new_rows", Limit: 1, Nested: map[string]params.Indexed{"cells": cellForms.Rows()}})
)

func savedTable() []tableRow {
	return []tableRow{
		{ID: 7, Name: "Phone", Price: "9.50", Sold: true, kept: "x", Cells: []tableCell{{40, "Red"}, {41, "Small"}}},
		{ID: 5, Name: "Tablet", Price: "20", Cells: []tableCell{{40, "Blue"}, {41, "Large"}}},
	}
}

func posted(fields ...string) *http.Request {
	form := url.Values{}
	for pair := range slices.Chunk(fields, 2) {
		form.Add(pair[0], pair[1])
	}
	return &http.Request{PostForm: form}
}

func TestTableOfOwnRows(t *testing.T) {
	rows, err := rowForms.Parse("rows", savedTable(), posted(
		"rows[0][id]", "5", "rows[0][price]", "abc",
		"rows[3][id]", "7", "rows[3][sold]", "0", "rows[3][cells][0][id]", "41", "rows[3][cells][0][value]", "Medium"), nil)
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	phone, tablet := rows[0].Input, rows[1].Input
	if phone.ID != 7 || phone.Sold || phone.Name != "Phone" || phone.Price != "9.50" || phone.kept != "x" || !rows[0].Original.Sold {
		t.Error("lost what the form didn't send", phone)
	}
	if tablet.ID != 5 || tablet.Price != "abc" || !rows[1].Changed {
		t.Error("lost the typed text", tablet)
	}
	prefix, sent := rows[0].Nested("cells")
	cells, err := cellForms.Bind(prefix, phone.Cells, sent, false, nil)
	if err != nil || len(cells) != 2 || cells[0].Input.Value != "Red" || cells[1].Input != (tableCell{41, "Medium"}) || cells[0].Changed {
		t.Fatal(cells, err)
	}
}

// The option was removed in another tab, and so was one row.
func TestStaleTable(t *testing.T) {
	rows, err := rowForms.Parse("rows", savedTable(), posted("rows[0][id]", "7", "rows[0][name]", "Typed", "rows[1][id]", "99", "rows[1][name]", "Gone"), nil)
	if !errors.Is(err, params.ErrRowConflict) || len(rows) != 2 || rows[0].Input.Name != "Typed" || rows[1].Input.Name != "Tablet" {
		t.Fatal("lost the typed text", rows, err)
	}
	if field, fieldErr := rows[0].Field("name"); fieldErr != nil || field.Value != "Typed" {
		t.Error(field, fieldErr)
	}
	for name, form := range map[string]*http.Request{
		"no ID":       posted("rows[0][id]", "7", "rows[1][name]", "Forged"),
		"blank ID":    posted("rows[0][id]", "", "rows[0][name]", ""),
		"repeated ID": posted("rows[0][id]", "7", "rows[1][id]", "7"),
		"not a row":   posted("rows[x][name]", "7"),
	} {
		if rows, err := rowForms.Parse("rows", savedTable(), form, nil); !errors.Is(err, params.ErrIndexed) || rows != nil {
			t.Error(name, rows, err)
		}
	}
}

// A new row has no ID, but its cells are for options that already exist.
func TestNewRowWithCells(t *testing.T) {
	blank := tableRow{Cells: []tableCell{{ID: 40}, {ID: 41}}}
	send := func(option string) ([]web.ChildRecord[tableCell, tableCell], error) {
		t.Helper()
		rows, err := newRows.Parse("new", nil, posted("new[0][name]", "Watch", "new[0][price]", "3", "new[0][sold]", "0",
			"new[0][cells][0][id]", option, "new[0][cells][0][value]", "Green"), nil)
		if err != nil || len(rows) != 1 || rows[0].ID != 0 || rows[0].Input.Name != "Watch" {
			t.Fatal(rows, err)
		}
		prefix, sent := rows[0].Nested("cells")
		return cellForms.Bind(prefix, blank.Cells, sent, false, nil)
	}
	if cells, err := send("41"); err != nil || len(cells) != 2 || cells[1].Input != (tableCell{41, "Green"}) {
		t.Error(cells, err)
	}
	if _, err := send("42"); !errors.Is(err, params.ErrRowConflict) {
		t.Error("accepted an option that is gone", err)
	}
}

func TestRowWritesItsID(t *testing.T) {
	rows, err := rowForms.Parse("rows", savedTable(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := new(web.Controller)
	c.Request = &http.Request{}
	body := func(f web.FormBuilder) (template.HTML, error) { return f.TextField("price") }
	write := func(out template.HTML, writeErr error) string {
		t.Helper()
		if writeErr != nil {
			t.Fatal(writeErr)
		}
		return string(out)
	}
	if out := write(c.Helpers().FieldsForBlock(rows[1], web.FieldsOptions{}, body)); !strings.HasPrefix(out, `<input type="hidden" name="rows[1][id]" value="5">`) || !strings.Contains(out, `name="rows[1][price]"`) {
		t.Error(out)
	}
	if out := write(c.Helpers().FieldsForBlock(rows[1].Form, web.FieldsOptions{}, body)); strings.Contains(out, "hidden") {
		t.Error("an app that writes its own ID now sends two", out)
	}
	if out := write(c.Helpers().FieldsForBlock(rows[1], web.FieldsOptions{}, web.FormBuilder.Rows)); !strings.Contains(out, `name="rows[1][id]"`) || !strings.Contains(out, `name="rows[1][sold]"`) {
		t.Error("lost a declared field", out)
	}
	added, err := newRows.Parse("new", nil, posted("new[0][name]", "Watch", "new[0][price]", "3", "new[0][sold]", "0"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if out := write(c.Helpers().FieldsForBlock(added[0], web.FieldsOptions{}, body)); strings.Contains(out, "hidden") {
		t.Error("a new row has an ID", out)
	}
	id := `<input type="hidden" name="rows[1][id]" value="5">`
	for name, block := range map[string]func(web.FormBuilder) (template.HTML, error){
		// Only a cell can hold an input. A browser moves others out of the table.
		"table row": func(f web.FormBuilder) (template.HTML, error) {
			label, labelErr := f.Label("name")
			field, fieldErr := f.TextField("name")
			return "<tr><td>" + label + "</td><td>" + field + "</td></tr>", errors.Join(labelErr, fieldErr)
		},
		"hidden first": func(f web.FormBuilder) (template.HTML, error) { return f.HiddenField("price") },
		"dropped": func(f web.FormBuilder) (template.HTML, error) {
			_, dropped := f.TextField("name")
			return "<p>Sold</p>", dropped
		},
	} {
		out := write(c.Helpers().FieldsForBlock(rows[1], web.FieldsOptions{}, block))
		if strings.Count(out, id) != 1 || name == "table row" && !strings.Contains(out, "</td><td>"+id+"<input") {
			t.Error(name, out)
		}
	}
	if _, err := c.Helpers().FieldsForBlock(rows[1], web.FieldsOptions{}, func(f web.FormBuilder) (template.HTML, error) { return f.HiddenField("sold") }); err == nil || !strings.Contains(err.Error(), "needs CheckBox") {
		t.Error("wrote a hidden field that the server refuses", err)
	}
	if _, err := c.Helpers().FieldsForBlock(rows[0], web.FieldsOptions{}, func(web.FormBuilder) (template.HTML, error) { return "", errors.ErrUnsupported }); !errors.Is(err, errors.ErrUnsupported) {
		t.Error(err)
	}
}

type wrongValidate struct {
	ID   int64
	Name string `form:"name" label:"Name"`
}

func (wrongValidate) Validate() error { return nil }

type driftedTag struct {
	ID   int64
	Name string `db:"title" form:"name" label:"Name"`
}

type checkedRow struct {
	ID   int64
	Name string `form:"name" label:"Name"`
}

func (r *checkedRow) Validate() (issues model.Errors[checkedRow]) {
	r.Name = strings.TrimSpace(r.Name)
	issues.Require(model.Field[checkedRow, string]("name"), r.Name, "Enter a name.")
	return issues
}

func TestOwnRowDefinition(t *testing.T) {
	options := web.ChildOptions{Name: "rows", Limit: 5}
	var problems []string
	for _, register := range []func(){
		func() { web.ChildRecordForm[wrongValidate, wrongValidate](options) },
		func() { web.ChildRecordForm[driftedTag, driftedTag](options) },
		func() { web.RecordForm[driftedTag, driftedTag]("row") },
	} {
		func() {
			defer func() { problems = append(problems, reflect.ValueOf(recover()).String()) }()
			register()
		}()
	}
	if len(problems) != 3 || !strings.Contains(problems[0], "Validate on web_test.wrongValidate must return") || !strings.Contains(problems[1], "mismatch for name") || problems[1] != problems[2] {
		t.Error(strings.Join(problems, "\n"))
	}
	var issues model.Errors[checkedRow]
	blank := posted("rows[0][id]", "1", "rows[0][name]", "  ", "rows[1][id]", "9")
	checked := web.ChildRecordForm[checkedRow, checkedRow](options)
	rows, err := checked.Parse("rows", []checkedRow{{1, "Tea"}}, blank, &issues)
	if !errors.Is(err, params.ErrRowConflict) || issues.Len() != 1 {
		t.Fatal(err, issues)
	}
	// Without issues, a mistake is an error even for a caller that ignores conflicts.
	_, err = checked.Parse("rows", []checkedRow{{1, "Tea"}}, blank, nil)
	if invalid, ok := errors.AsType[model.Errors[checkedRow]](err); !ok || invalid.Len() != 1 || errors.Is(err, params.ErrRowConflict) || web.ErrorStatus(err) != 422 {
		t.Fatal("hid a mistake", err)
	}
	if field, fieldErr := rows[0].Field("name"); fieldErr != nil || field.Error != "Enter a name." {
		t.Error("didn't check the row", field, fieldErr)
	}
	form, in := web.RecordForm[tableCell, tableCell]("cell")(web.FormTarget{}, tableCell{Value: "Red"}, nil)
	if field, fieldErr := form.Field("value"); fieldErr != nil || field.Value != "Red" || in.Value != "Red" {
		t.Error(field, fieldErr, in)
	}
}

// A component draws one control. The row's hint, value and error, and the hidden ID, arrive as usual.
func TestBuilderRenderer(t *testing.T) {
	t.Parallel()
	rows, err := rowForms.Parse("rows", savedTable(), posted("rows[1][id]", "5", "rows[1][price]", "soon", "rows[1][sold]", "1"), nil)
	if err == nil {
		t.Fatal("accepted a price that isn't a number")
	}
	c := new(web.Controller)
	c.Request = &http.Request{}
	var kinds []string
	own := func(c web.Control) (template.HTML, error) {
		kinds = append(kinds, c.Kind)
		box, failed := c.HTML()
		return "<b>" + box + "</b>", failed
	}
	page := func(c web.Control) (template.HTML, error) {
		c.Class = "page"
		return c.HTML()
	}
	broken := func(web.Control) (template.HTML, error) { return "", errors.New("no such style") }
	out, err := c.Helpers().FieldsForBlock(rows[1], web.FieldsOptions{Renderer: page}, func(f web.FormBuilder) (template.HTML, error) {
		if _, failed := f.WithRenderer(broken).CheckBox("sold"); failed == nil {
			t.Error("lost the component's error")
		}
		price, failed := f.RowBlock("price", web.RowBlockOptions{Hint: "In euros"}, func() (template.HTML, error) {
			control, failed := f.WithRenderer(own).TextField("price")
			return "<td>" + control + "</td>", failed
		})
		if failed != nil {
			return "", failed
		}
		plain, failed := f.WithRenderer(nil).CheckBox("sold")
		if failed != nil || strings.Contains(string(plain), "page") {
			t.Error("nil didn't give the default", plain, failed)
		}
		sold, failed := f.CheckBox("sold")
		if !strings.Contains(string(sold), `class="page"`) {
			t.Error("the form lost its own renderer", sold)
		}
		return price + sold, failed
	})
	if err != nil {
		t.Fatal(err)
	}
	got, id := string(out), `<input type="hidden" name="rows[1][id]" value="5">`
	if len(kinds) != 1 || strings.Count(got, id) != 1 || !strings.Contains(got, "<td>"+id+"<b><input") || strings.Count(got, "<b>") != 1 {
		t.Error("the renderer changed more than its control, or the ID moved", kinds, got)
	}
	for _, want := range []string{`value="soon"`, `aria-invalid="true"`, `-hint`, `-error`, "In euros"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %s", want, got)
		}
	}
}
