package inventory

import (
	"bytes"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"grail/internal/params"
	"grail/model"
	"grail/web"
)

type formDefinition struct{ params.Selection[Product] }

func formFor(fields ...model.Attribute[Product]) formDefinition {
	return formDefinition{params.Permit(fields...)}
}

type controls[T any] struct {
	web.Form[T]
	scope string
}

func (v controls[T]) Field(name string) (web.Field, error) {
	for _, field := range v.Fields {
		if field.Name == v.scope+"["+name+"]" {
			return field, nil
		}
	}
	return web.Field{}, fmt.Errorf("field %q is not in this form", name)
}

func (def formDefinition) bind(row Product, paths web.Paths, id int64, values url.Values) (controls[Product], permittedParams[Product]) {
	scope := def.Root()
	view := controls[Product]{web.NewForm[Product](scope, paths, id, nil), scope}
	input := cast(row, values, def.Selection)
	for _, column := range input.fields {
		var kind, value string
		switch column {
		case Products.Name:
			kind, value = "text", row.Name
		case Products.InventoryCount:
			kind, value = "integer", strconv.FormatInt(int64(row.InventoryCount), 10)
		default:
			continue
		}
		name := column.FieldName(nil)
		key := scope + "[" + name + "]"
		if raw := values[key]; len(raw) > 0 {
			value = raw[0]
		}
		label := strings.ReplaceAll(name, "_", " ")
		view.Fields = append(view.Fields, web.Field{ID: scope + "-" + name, Name: key, Kind: kind, Value: value, Label: strings.ToUpper(label[:1]) + label[1:]})
	}
	for issue := range input.issues.All() {
		found := false
		for i := range view.Fields {
			if view.Fields[i].Name == scope+"["+issue.Field+"]" {
				view.Fields[i].Error = issue.Message
				found = true
				break
			}
		}
		if !found {
			view.Summary = append(view.Summary, issue.String())
		}
	}
	return view, input
}

func TestNamedFormSelection(t *testing.T) {
	p := Products
	form := url.Values{"product[name]": {"Coffee"}, "product[inventory_count]": {"0"}}
	row := Product{ID: 7, Name: "Tea", InventoryCount: 2}
	stock := formFor(p.InventoryCount)
	view, input := stock.bind(row, "/products", row.ID, form)
	if _, err := view.Field("name"); err == nil || len(input.values) != 1 {
		t.Fatal("unpermitted field visible or writable")
	}
	if field, err := view.Field("inventory_count"); err != nil || field.Value != "0" || input.values[0].Name() != "inventory_count" {
		t.Fatal(field, err)
	}
	form.Set("product[inventory_count]", "bad")
	invalid := formFor(p.LockVersion, p.InventoryCount)
	view, input = invalid.bind(row, "/products", row.ID, form)
	if input.issues.Len() != 2 || len(view.Summary) != 1 || len(view.Fields) != 1 || view.Fields[0].Error != "Invalid value." {
		t.Fatal(view, input)
	}
}

func TestMatchingFormView(t *testing.T) {
	p := Products
	fields := []model.Attribute[Product]{p.Name, p.InventoryCount}
	def := formFor(fields...)
	fields[0] = p.LockVersion
	templates, err := web.Templates().ParseFiles("../web/templates/products/form.html")
	if err != nil {
		t.Fatal(err)
	}
	templates, err = templates.Parse(`{{define "custom"}}{{with .Field "inventory_count"}}<output id="{{.ID}}">{{.Value}}</output>{{end}}{{end}}`)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 8 {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			t.Parallel()
			row := Product{ID: int64(i + 1), Name: fmt.Sprintf("Tea & %d", i), InventoryCount: int32(20 + i)}
			initial, _ := def.bind(row, "/products", row.ID, nil)
			raw := fmt.Sprintf("<bad-%d>", i)
			values := url.Values{"product[inventory_count]": {raw}, "product[lock_version]": {"777"}, "password": {"hidden-secret"}}
			form, input := def.bind(row, "/products", row.ID, values)
			values.Set("product[inventory_count]", "0")
			if input.issues.Len() != 1 || len(input.values) > 0 || initial.Fields[1].Value != strconv.Itoa(20+i) || initial.Fields[1].Error != "" {
				t.Fatal(initial, form, input)
			}
			var out bytes.Buffer
			page := map[string]any{"Form": form, "Token": "test", "Version": "0", "Paths": web.Paths("/products")}
			if err := templates.ExecuteTemplate(&out, "form", page); err != nil {
				t.Fatal(err)
			}
			html := out.String()
			for _, part := range []string{fmt.Sprintf(`action="/products/%d"`, row.ID), fmt.Sprintf(`value="Tea &amp; %d"`, i), fmt.Sprintf(`value="&lt;bad-%d&gt;"`, i), `aria-invalid="true"`, `name="_method" value="PATCH"`, `name="version" value="0"`} {
				if !strings.Contains(html, part) {
					t.Fatalf("missing %s in %s", part, html)
				}
			}
			if strings.Contains(html, raw) || strings.Contains(html, "hidden-secret") || strings.Contains(html, "777") {
				t.Fatal(html)
			}
			out.Reset()
			if err := templates.ExecuteTemplate(&out, "custom", form); err != nil || out.String() != fmt.Sprintf(`<output id="product-inventory_count">&lt;bad-%d&gt;</output>`, i) {
				t.Fatal(out.String(), err)
			}
		})
	}
}
