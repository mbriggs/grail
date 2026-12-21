package params

import (
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/formvalue"
	"github.com/mbriggs/grail/model"
)

type request struct {
	Count  *int16 `db:"count"`
	Name   string `db:"name"`
	Active bool   `db:"active"`
}

const name = model.Field[request, string]("name")
const count = model.Field[request, int16]("count")
const active = model.Field[request, bool]("active")

func TestPolicy(t *testing.T) {
	req := httptest.NewRequestWithContext(t.Context(), "POST", "/?request[name]=query", strings.NewReader("request[name]=body&request[active]=0&request[count]=32767&item[name]=alt"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if err := req.ParseForm(); err != nil {
		t.Fatal(err)
	}
	values := req.PostForm
	cols := []model.Attribute[request]{name, count}
	selection := Permit(cols...)
	cols[0] = active
	got, err := selection.Apply(request{Active: true}, values)
	if err != nil || !got.Active || got.Name != "body" || got.Count == nil || *got.Count != 32767 || !selection.Supplied(values, count) || selection.Supplied(values, active) {
		t.Fatal(got, err)
	}
	alt, err := selection.WithRoot("item").Apply(request{Active: true}, values)
	if err != nil || alt.Name != "alt" || alt.Count != nil {
		t.Fatal(alt, err)
	}
	other, err := selection.Apply(got, url.Values{"request[name]": {""}})
	if err != nil || other.Name != "" || other.Count != got.Count {
		t.Fatal(other, err)
	}
	var nilField *model.Field[request, string]
	for _, s := range []Selection[request]{
		{}, Permit[request](), Permit(name, name), Permit(name, name).WithRoot("item"),
		Permit(name, model.Field[request, int32]("count")), Permit(name, model.Field[request, string]("x[y]")),
		Permit(name, nil), Permit(name, nilField), selection.WithRoot(""), selection.WithRoot("request[id]"),
	} {
		var issues model.Errors[request]
		if _, err := s.Apply(request{Active: true}, values); !errors.As(err, &issues) || issues.Len() == 0 {
			t.Fatal("invalid policy", s, err)
		}
	}
}

func TestScalarHistories(t *testing.T) {
	selection := Permit(name, count, active)
	// Invalid and missing submissions must leave the original exactly intact,
	// including the address and contents of nullable values.
	n := int16(42)
	old := request{Name: "old", Count: &n, Active: true}
	for _, token := range []string{"", "null", "0", "-32768", "32768", "1.2", `"3"`, "[]"} {
		for _, flag := range []string{"", "false", "true", "null", "0"} {
			raw := map[string]json.RawMessage{"ignored": []byte("42")}
			if token != "" {
				raw["count"] = []byte(token)
			}
			if flag != "" {
				raw["active"] = []byte(flag)
			}
			row, err := selection.ApplyJSON(old, raw)
			valid := (token != "" || flag != "") && (flag == "" || flag == "true" || flag == "false") && (token == "" || token == "null" || token == "0" || token == "-32768")
			if (err == nil) != valid || n != 42 || row.Name != "old" || (!valid && row != old) {
				t.Fatal(token, flag, row, err)
			}
			if !valid {
				continue
			}
			if row.Active != (flag != "false") {
				t.Fatal(flag, row)
			}
			switch token {
			case "":
				if row.Count != old.Count {
					t.Fatal(row)
				}
			case "null":
				if row.Count != nil {
					t.Fatal(row)
				}
			default:
				if row.Count == nil || strconv.Itoa(int(*row.Count)) != token {
					t.Fatal(row)
				}
			}
		}
	}
}

func TestRepeatedAndMalformedScalars(t *testing.T) {
	selection := Permit(name, count, active)
	for _, body := range []string{"request[name]=x&request[name]=y", "request[count]=32768", "request[name]=%ff", "request[name]=%00", "request[active]=1&request[active]=0", "request[count]=0&request[count]=1", "request[active]=no", "request[count][]=2"} {
		values, err := url.ParseQuery(body)
		if err != nil {
			t.Fatal(err)
		}
		old := request{Name: "keep"}
		if row, err := selection.Apply(old, values); err == nil || row != old {
			t.Fatal(body, row, err)
		}
	}
	for _, pair := range []struct {
		raw  string
		want bool
	}{{"1", true}, {"0", false}, {"true", true}, {"false", false}} {
		got, err := selection.Apply(request{Active: true}, url.Values{"request[active]": {pair.raw}})
		if err != nil || got.Active != pair.want {
			t.Fatal(pair, got, err)
		}
	}
}

func FuzzSignedInteger(f *testing.F) {
	for _, s := range []string{"0", "-32769", "+32767", "2147483648", "-9223372036854775808", "9223372036854775808", " 9 ", "1.0"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		v := value{form: []string{s}}
		check := func(width int, got int64, err error) {
			want, bad := strconv.ParseInt(strings.TrimSpace(s), 10, width)
			if (err == nil) != (bad == nil) || err == nil && got != want || err != nil && got != 42 {
				t.Fatal(s, width, got, err)
			}
		}
		a, b, c := int16(42), int32(42), int64(42)
		err := set(&a, v)
		check(16, int64(a), err)
		err = set(&b, v)
		check(32, int64(b), err)
		err = set(&c, v)
		check(64, c, err)
	})
}

func TestFieldResolution(t *testing.T) {
	type APIKey struct {
		Display string `db:"display_name"`
		private string `db:"private"`
		Ignored string `db:"-"`
		A       string `db:"duplicate"`
		B       string `db:"duplicate"`
	}
	type field = model.Field[APIKey, string]
	sel := Permit(field("display_name"))
	input := url.Values{"api_key[display_name]": {"new"}}
	before := APIKey{Display: "old", private: "unchanged"}
	got, err := sel.Apply(before, input)
	if err != nil || got.Display != "new" || got.private != before.private || sel.Root() != "api_key" {
		t.Fatal(got, err)
	}
	for _, name := range []field{"private", "-", "duplicate", "missing"} {
		bad := Permit(field("display_name"), name)
		if got, err := bad.Apply(before, input); err == nil || got != before {
			t.Fatal(name, got, err)
		}
	}
}

func TestCalendarInput(t *testing.T) {
	type delivery struct {
		Day   time.Time  `db:"day"`
		Until *time.Time `db:"until"`
	}
	s := Permit(model.Field[delivery, time.Time]("day"), model.Field[delivery, time.Time]("until"))
	leap := time.Date(2024, 2, 29, 0, 0, 0, 0, time.UTC)
	old := delivery{Day: leap.AddDate(0, 0, 1), Until: &leap}
	for _, raw := range []string{"", "0000-01-01", "2023-02-29", "2024-2-29", "2024-02-29T00:00:00Z", "2024-02-29 ", "2024-02-29", "0001-01-01", "9999-12-31"} {
		wantOK := raw == "2024-02-29" || raw == "0001-01-01" || raw == "9999-12-31"
		encoded, err := json.Marshal(raw)
		if err != nil {
			t.Fatal(err)
		}
		form, err := s.Apply(old, url.Values{"delivery[day]": {raw}})
		obj, other := s.ApplyJSON(old, map[string]json.RawMessage{"day": encoded})
		if (err == nil) != wantOK || (other == nil) != wantOK || form != obj {
			t.Fatal(raw, form, err, obj, other)
		}
		if !wantOK && form != old {
			t.Fatal("changed after rejection", raw, form)
		}
		if wantOK && (form.Day.Location() != time.UTC || form.Day.Format(time.DateOnly) != raw || form.Until != old.Until) {
			t.Errorf("%q: %+v %v, %+v %v", raw, form, err, obj, other)
		}
	}
	cleared, err := s.ApplyJSON(old, map[string]json.RawMessage{"until": []byte("null")})
	if err != nil || cleared.Until != nil || cleared.Day != old.Day {
		t.Fatal(cleared, err)
	}
	for _, raw := range []string{"null", "123", "false"} {
		if got, err := s.ApplyJSON(old, map[string]json.RawMessage{"day": []byte(raw)}); err == nil || got != old {
			t.Fatal(got, err)
		}
	}
}

type inputBox[T any] struct {
	Value T `db:"value"`
}

func TestSelectionBoundary(t *testing.T) {
	for _, broken := range []Selection[request]{{}, Permit(name, name), Permit(name, nil), Permit(name).WithRoot("")} {
		func() {
			defer func() {
				if recover() == nil {
					t.Error("invalid selection reached request handling")
				}
			}()
			broken.Must()
		}()
	}
	good := Permit(name).WithRoot("edit").Must()
	if key, ok := good.Key(name); !ok || key != "edit[name]" {
		t.Fatal(key, ok)
	}
	if _, err := good.Apply(request{}, url.Values{"edit[name]": {"one", "two"}}); err == nil {
		t.Fatal("accepted repeated scalar")
	}

	type unnamed = struct {
		Value string `db:"value"`
	}
	anon := model.Field[unnamed, string]("value")
	generic := model.Field[inputBox[string], string]("value")
	a, b := Permit(anon), Permit(generic)
	if _, ok := a.Key(anon); a.Err() == nil || ok {
		t.Error("exposed anonymous root")
	}
	if _, ok := b.Key(generic); b.Err() == nil || ok {
		t.Error("exposed generic root")
	}
	if _, err := b.ApplyJSON(inputBox[string]{}, map[string]json.RawMessage{"value": []byte(`"new"`)}); err == nil {
		t.Error("JSON bypassed invalid definition")
	}
	if key, ok := b.WithRoot("box").Key(generic); !ok || key != "box[value]" {
		t.Fatal(key, ok)
	}
	for _, s := range []Selection[request]{Permit(name, name), Permit(name, nil), Permit(name).WithRoot("x[y]")} {
		if key, ok := s.Key(name); ok || key != "" || s.Err() == nil {
			t.Errorf("invalid selection exposed %q", key)
		}
		old := request{Name: "old"}
		if got, err := s.Apply(old, url.Values{"request[name]": {"new"}}); err == nil || got != old {
			t.Errorf("invalid selection applied: %+v, %v", got, err)
		}
	}
}

func TestCheckboxEdit(t *testing.T) {
	edit := Permit(name, active)
	old := request{Name: "old"}
	for _, tc := range []struct {
		raw            []string
		valid, checked bool
	}{
		{nil, true, false}, {[]string{"0"}, true, false}, {[]string{"0", "1"}, true, true},
		{[]string{"1", "0"}, false, false}, {[]string{"1", "1"}, false, false}, {[]string{"0", "1", "1"}, false, false},
	} {
		values := url.Values{"request[name]": {"new"}, "request[active]": tc.raw}
		got, err := edit.Apply(old, values)
		want := old
		if tc.valid {
			want.Name = "new"
			want.Active = tc.checked
		}
		if (err == nil) != tc.valid || got != want || edit.Supplied(values, active) != (tc.valid && len(tc.raw) > 0) {
			t.Errorf("%v: %+v, %v, supplied %v", tc.raw, got, err, edit.Supplied(values, active))
		}
	}
}

func TestNullableCheckbox(t *testing.T) {
	type settings struct {
		Enabled *bool  `db:"enabled"`
		Label   string `db:"label"`
	}
	enabled := model.Field[settings, bool]("enabled")
	edit := Permit(model.Field[settings, string]("label"), enabled)
	before := false
	old := settings{Enabled: &before}
	kept, err := edit.Apply(old, url.Values{"settings[label]": {"new"}})
	if err != nil || kept.Enabled != old.Enabled {
		t.Fatal(kept, err)
	}
	checked, err := edit.Apply(old, url.Values{"settings[enabled]": {"0", "1"}})
	if err != nil || checked.Enabled == nil || !*checked.Enabled || before {
		t.Fatal(checked, err)
	}
	cleared, err := edit.ApplyJSON(checked, map[string]json.RawMessage{"enabled": []byte("null")})
	if err != nil || cleared.Enabled != nil || !*checked.Enabled {
		t.Fatal(cleared, err)
	}

	// A blank text control can clear a nullable bool. A submitted
	// checkbox must include the hidden 0, even when unchecked.
	blank := url.Values{"settings[label]": {"new"}, "settings[enabled]": {""}}
	text, err := edit.Apply(checked, blank)
	if err != nil || text.Enabled != nil || text.Label != "new" {
		t.Fatal(text, err)
	}
	boxes := edit.WithCheckboxes()
	rejected, err := boxes.Apply(checked, blank)
	if err == nil || rejected != checked || boxes.Supplied(blank, enabled) {
		t.Fatal(rejected, err)
	}
	off, err := boxes.Apply(checked, url.Values{"settings[enabled]": {"0"}})
	if err != nil || off.Enabled == nil || *off.Enabled || !*checked.Enabled {
		t.Fatal(off, err)
	}
}

func TestJSONObject(t *testing.T) {
	for _, bad := range []string{`null`, `[]`, `{} {}`, `{"x":1,"\u0078":2}`, `{"item":{"x":1,"x":2}}`, "{\"x\":\"\xff\"}"} {
		if v, ok := JSONObject([]byte(bad)); ok || v != nil {
			t.Errorf("accepted %q: %v", bad, v)
		}
	}
	outer, ok := JSONObject([]byte(`{"item":{"id":9007199254740993}}`))
	obj, nested := JSONObject(outer["item"])
	if !ok || !nested || string(obj["id"]) != "9007199254740993" {
		t.Fatal(obj)
	}
}

func TestFileField(t *testing.T) {
	type input struct {
		Photo *multipart.FileHeader `db:"photo"`
		Title string                `db:"title"`
	}
	const title = model.Field[input, string]("title")
	const photo = model.Field[input, *multipart.FileHeader]("photo")
	selection := Permit(title, photo).Must()
	old := input{Title: "old", Photo: &multipart.FileHeader{Filename: "old.png"}}
	f := &multipart.FileHeader{Filename: "new.png"}
	for _, tc := range []struct {
		fields url.Values
		files  map[string][]*multipart.FileHeader
		want   input
		valid  bool
	}{
		{nil, map[string][]*multipart.FileHeader{"input[photo]": {f}}, input{Title: "old", Photo: f}, true},
		{url.Values{"input[title]": {"new"}}, nil, input{Title: "new", Photo: old.Photo}, true},
		{url.Values{"input[title]": {"new"}, "input[photo]": {""}}, nil, input{Title: "new", Photo: old.Photo}, true},
		{url.Values{"input[title]": {"new"}, "input[photo]": {"", ""}}, nil, old, false},
		{url.Values{"input[title]": {"new"}, "input[photo]": {""}, "input[photo][]": {""}}, nil, old, false},
		{url.Values{"input[title]": {"new"}}, map[string][]*multipart.FileHeader{"input[photo]": {f, f}}, old, false},
		{url.Values{"input[photo]": {""}}, map[string][]*multipart.FileHeader{"input[photo]": {f}}, old, false},
		{url.Values{"input[photo]": {"fake"}}, nil, old, false},
		{nil, map[string][]*multipart.FileHeader{"input[photo]": {nil}}, old, false},
		{nil, map[string][]*multipart.FileHeader{"input[title]": {f}, "input[photo]": {f}}, old, false},
	} {
		got, err := selection.ApplyMultipart(old, &multipart.Form{Value: tc.fields, File: tc.files})
		if (err == nil) != tc.valid || got != tc.want {
			t.Errorf("%+v got %+v, %v", tc, got, err)
		}
	}
	empty := url.Values{"input[photo]": {""}}
	got, err := selection.ApplyMultipart(old, &multipart.Form{Value: empty})
	if issues, ok := errors.AsType[model.Errors[input]](err); !ok || !issues.HasCode(nil, "missing") || got != old || selection.Supplied(empty, photo) {
		t.Fatalf("unselected control should be absent: %+v, %v", got, err)
	}
	for _, raw := range []string{"null", `{"Filename":"fake"}`} {
		if got, err := selection.ApplyJSON(old, map[string]json.RawMessage{"photo": []byte(raw)}); err == nil || got != old {
			t.Fatal("accepted JSON file")
		}
	}
	if Permit(model.Field[input, *multipart.FileHeader]("title")).Err() == nil {
		t.Fatal("file bound to a string")
	}
}

func TestAlternateFormKeys(t *testing.T) {
	fields := Permit(name, count).WithRoot("item").Must()
	old := request{Name: "old"}
	for _, key := range []string{"item[count(1)]", "item[count(2i)]", "item[count(30f)]", "item[count][]", "item[count][0]"} {
		values := url.Values{"item[name]": {"new"}, key: {"1"}}
		if got, err := fields.Apply(old, values); err == nil || got != old {
			t.Fatalf("partially applied %s", key)
		}
		delete(values, key)
		form := &multipart.Form{Value: values, File: map[string][]*multipart.FileHeader{key: {{Filename: "one"}}}}
		if got, err := fields.ApplyMultipart(old, form); err == nil || got != old {
			t.Fatalf("partially applied file %s", key)
		}
	}
	values := url.Values{"item[name]": {"new"}, "other[count(1)]": {"1"}, "item[ignored][]": {"x"}}
	if got, err := fields.Apply(old, values); err != nil || got.Name != "new" {
		t.Fatal(got, err)
	}
}

func TestEmbeddedEdit(t *testing.T) {
	type Edit struct {
		Name  string `db:"name"`
		Admin bool   `db:"admin"`
	}
	type upload struct {
		Photo *multipart.FileHeader `db:"photo"`
		Edit
	}
	fields := Permit(model.Field[upload, string]("name"), model.Field[upload, *multipart.FileHeader]("photo")).Must()
	old := upload{Edit: Edit{Name: "Tea"}}
	file := &multipart.FileHeader{Filename: "tea.jpg"}
	form := &multipart.Form{File: map[string][]*multipart.FileHeader{"upload[photo]": {file}}, Value: url.Values{"upload[name]": {"Coffee"}, "upload[admin]": {"1"}}}
	got, err := fields.ApplyMultipart(old, form)
	if err != nil || got.Name != "Coffee" || got.Photo != file || got.Admin || old.Name != "Tea" {
		t.Fatal(got, err)
	}
	type pointer struct{ *Edit }
	type private struct{ Edit }
	type hidden struct{ private }
	type duplicate struct {
		Alias string `db:"name"`
		Edit
	}
	type shadow struct {
		Name string
		Edit
	}
	for _, err := range []error{
		Permit(model.Field[pointer, string]("name")).Err(),
		Permit(model.Field[hidden, string]("name")).Err(),
		Permit(model.Field[duplicate, string]("name")).Err(),
		Permit(model.Field[shadow, string]("name")).Err(),
	} {
		if err == nil {
			t.Fatal("unsafe field accepted")
		}
	}
}

func TestCheckboxPolicy(t *testing.T) {
	base := Permit(name, active)
	edit := base.WithCheckboxes()
	old := request{Name: "old", Active: true}
	for _, input := range []string{"1", "true", "false"} {
		values := url.Values{"request[name]": {"new"}, "request[active]": {input}}
		if got, err := edit.Apply(old, values); err == nil || got != old || edit.Supplied(values, active) {
			t.Fatalf("%q: %+v, %v", input, got, err)
		}
		if _, err := base.Apply(old, values); err != nil {
			t.Fatal(err)
		}
	}
	got, err := edit.ApplyJSON(old, map[string]json.RawMessage{"active": []byte("false")})
	if err != nil || got.Active {
		t.Fatal(got, err)
	}
}

func TestNullableEmptyForm(t *testing.T) {
	n := int16(3)
	got, err := Permit(count).Apply(request{Count: &n}, url.Values{"request[count]": {""}})
	if err != nil || got.Count != nil {
		t.Fatalf("got %#v, %v", got, err)
	}
}

func TestNullableBlankStrings(t *testing.T) {
	type edit struct {
		Name *string `db:"name" form:"name"`
		Bio  string  `db:"bio" form:"bio"`
	}
	old := edit{Name: new("initial")}
	for _, selection := range []Selection[edit]{Permit(model.Field[edit, string]("name"), model.Field[edit, string]("bio")), Tagged[edit]("edit")} {
		patch := selection.WithBlankStrings()
		got, err := patch.Apply(edit{}, url.Values{"edit[bio]": {"intro"}})
		if err != nil || got.Name != nil {
			t.Fatal(got, err)
		}
		blank := url.Values{"edit[name]": {""}}
		got, err = selection.Apply(old, blank)
		if err != nil || got.Name != nil || *old.Name != "initial" {
			t.Fatal(got, err)
		}
		got, err = patch.Apply(old, blank)
		if err != nil || got.Name == nil || *got.Name != "" || *old.Name != "initial" {
			t.Fatal(got, err)
		}
		for _, mode := range []Selection[edit]{selection, patch} {
			got, err = mode.ApplyJSON(old, map[string]json.RawMessage{"name": []byte(`""`)})
			if err != nil || got.Name == nil || *got.Name != "" {
				t.Fatal(got, err)
			}
			got, err = mode.ApplyJSON(old, map[string]json.RawMessage{"name": []byte("null")})
			if err != nil || got.Name != nil {
				t.Fatal(got, err)
			}
		}
	}
}

func TestPermitNumericFormats(t *testing.T) {
	type item struct {
		Amount string  `db:"amount"`
		Units  int     `db:"units"`
		Rate   float64 `db:"rate"`
	}
	if Permit[item](formvalue.Column[item]{Name: "rate", Kind: "decimal"}).Err() == nil {
		t.Fatal("accepted an approximate field for an exact decimal")
	}
	edit := Permit[item](
		formvalue.Column[item]{Name: "amount", Kind: "decimal"},
		model.Field[item, int]("units"),
		model.Field[item, float64]("rate"),
	).Must()
	const amount = "9007199254740993.01"
	got, err := edit.Apply(item{}, url.Values{
		"item[amount]": {amount}, "item[units]": {" 2 "}, "item[rate]": {"0.25"},
	})
	if err != nil || got.Amount != amount || got.Units != 2 || got.Rate != 0.25 {
		t.Fatal(got, err)
	}
}
