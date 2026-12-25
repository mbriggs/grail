package web_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/web"
)

func TestFields(t *testing.T) {
	type item struct{}
	count := model.Field[item, int32]("count")
	title := model.Field[item, string]("title")
	f := web.NewForm[item]("item", "/items", 7, url.Values{"item[count]": {"7x"}, "item[admin]": {"yes"}})
	web.Integer(&f, count, "Count", 2)
	web.Text(&f, title, "Title", "old")
	if f.Fields[0].Kind != "integer" || f.Fields[1].Kind == "integer" {
		t.Fatal(f.Fields)
	}
	var e model.Errors[item]
	e.Require(title, "", "name required")
	f.AddErrors(e)
	if f.OK() || len(f.Fields) != 2 || f.Fields[0].Value != "7x" || f.Fields[0].Error == "" || f.Fields[1].Error != "name required" || f.Action != "/items/7" {
		t.Fatal(f)
	}
}

func TestScalarFormInput(t *testing.T) {
	type item struct{}
	title := model.Field[item, string]("title")
	count := model.Field[item, int64]("count")
	for _, test := range []struct {
		values []string
		valid  bool
	}{
		{[]string{"0"}, true},
		{[]string{"0", "0"}, false},
		{[]string{"1", "bad"}, false},
		{[]string{"bad", "1"}, false},
		{[]string{"\xff"}, false},
		{[]string{"1\x00"}, false},
	} {
		for _, key := range []string{"item[title]", "item[count]"} {
			v := url.Values{"item[title]": {"Tea"}, "item[count]": {"2"}, "item[ids][]": {"1", "2"}}
			v[key] = test.values
			f := web.NewForm[item]("item", "/items", 0, v)
			web.Text(&f, title, "Title", "")
			web.Integer(&f, count, "Count", 5)
			for range 2 {
				if f.OK() != test.valid {
					t.Fatalf("%s = %q: %+v", key, test.values, f.Fields)
				}
				for _, field := range f.Fields {
					if (field.Error != "") != (field.Name == key && !test.valid) || field.Value != v.Get(field.Name) {
						t.Fatalf("%s = %q: %+v", key, test.values, field)
					}
				}
			}
		}
	}
}

func TestValidationSummary(t *testing.T) {
	type item struct{}
	name := model.Field[item, string]("name")
	count := model.Field[item, int32]("count")
	hidden := model.Field[item, string]("account")
	f := web.NewForm[item]("item", "/items", 0, url.Values{"item[count]": {"bad"}})
	web.Text(&f, name, "Name", "")
	web.Integer(&f, count, "Count", 0)
	var e model.Errors[item]
	e.AddBase("closed", "Store <closed>")
	e.Add(hidden, "Check account.")
	e.AddCode(name, "blank", "Missing.")
	e.AddCode(name, "too_short", "Too short.")
	e.Add(count, "Must be positive.")
	f.AddErrors(e)
	for range 2 {
		if f.OK() {
			t.Fatal("accepted invalid form")
		}
	}
	var body bytes.Buffer
	if err := renderFields(&body, f, true); err != nil {
		t.Fatal(err)
	}
	html := body.String()
	for _, want := range []string{"Store &lt;closed&gt;", "account: Check account.", "Missing. Too short.", "Name: Missing.", "Enter a whole number.", `value="bad"`} {
		if strings.Count(html, want) != 1 {
			t.Errorf("expected one %q in %s", want, html)
		}
	}
	if strings.Contains(html, "Must be positive.") {
		t.Fatal(html)
	}
	wantIssues := []model.Issue{
		{Field: "count", Code: "not_an_integer", Message: "Enter a whole number."},
		{Code: "closed", Message: "Store <closed>"},
		{Field: "account", Code: "invalid", Message: "Check account."},
		{Field: "name", Code: "blank", Message: "Missing."},
		{Field: "name", Code: "too_short", Message: "Too short."},
	}
	for range 2 {
		f.Localize(func(issue model.Issue) string {
			if issue.Code == "invalid" {
				return ""
			}
			return "<" + issue.Code + ">"
		})
		if !slices.Equal(f.Issues, wantIssues) || !slices.Equal(f.Summary, []string{"<closed>", "account: Check account.", "Name: <blank>", "Name: <too_short>"}) || f.Fields[0].Error != "<blank> <too_short>" || f.Fields[1].Error != "<not_an_integer>" || f.Fields[1].Value != "bad" {
			t.Fatal(f)
		}
		body.Reset()
		if err := renderFields(&body, f, false); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(body.String(), "&lt;blank&gt; &lt;too_short&gt;") || !strings.Contains(body.String(), "&lt;closed&gt;") {
			t.Fatal(body.String())
		}
	}
	f.Localize(nil)
	if !slices.Equal(f.Issues, wantIssues) || f.Fields[0].Error != "Missing. Too short." || f.Summary[0] != "Store <closed>" {
		t.Fatal(f)
	}
}

func TestRailsFormErrors(t *testing.T) {
	out := testcases.RailsFixture(t, []string{"activesupport", "activemodel"}, nil, "testdata/form_errors.rb")
	type product struct{}
	const name = model.Field[product, string]("name")
	f := web.NewForm[product]("product", "/products", 0, nil)
	web.Text(&f, name, "Name", "")
	var errs model.Errors[product]
	errs.AddCode(name, "blank", "en-blank")
	errs.AddCode(name, "too_short", "en-short")
	errs.AddBase("closed", "en-closed")
	f.AddErrors(errs)
	if f.OK() {
		t.Fatal("accepted invalid product")
	}
	var got [][]any
	for _, locale := range []string{"en", "fr", "en"} {
		if locale == "en" {
			f.Localize(nil)
		} else {
			f.Localize(func(issue model.Issue) string {
				return map[string]string{"blank": "fr-blank", "too_short": "fr-short", "closed": "fr-closed"}[issue.Code]
			})
		}
		var codes []string
		for _, issue := range f.Issues {
			if issue.Field == "name" {
				codes = append(codes, issue.Code)
			}
		}
		got = append(got, []any{codes, f.Fields[0].Error, f.Summary})
	}
	data, err := json.Marshal(got)
	if err != nil || !bytes.Equal(data, bytes.TrimSpace(out)) {
		t.Fatalf("Go %s, Active Model %s, err %v", data, out, err)
	}
}

func TestInt64Form(t *testing.T) {
	type item struct{}
	count := model.Field[item, int64]("count")
	for _, raw := range []string{"9223372036854775807", "9223372036854775808"} {
		f := web.NewForm[item]("item", "/items", 0, url.Values{"item[count]": {raw}})
		n := web.Integer(&f, count, "Count", 0)
		valid := f.OK()
		if f.Fields[0].Value != raw || valid != (raw == "9223372036854775807") || valid && n != 9223372036854775807 {
			t.Fatal(raw, n, f)
		}
	}
}

func TestBoundForm(t *testing.T) {
	type item struct {
		Title  string `db:"title" form:"title" label:"Title"`
		Secret string `db:"secret"`
		Count  int32  `db:"count" form:"count" label:"Count"`
	}
	title := model.Field[item, string]("title")
	count := model.Field[item, int32]("count")
	bind := web.RecordForm[item, item]("edit")
	old := item{Title: "Tea", Count: 8, Secret: "stored secret"}
	for name, edit := range map[string]params.Selection[item]{
		"columns": params.Permit(title, count).WithRoot("edit"),
		"tags":    params.Tagged[item]("edit"),
	} {
		t.Run(name, func(t *testing.T) {
			for _, titles := range [][]string{nil, {""}, {"<Coffee>"}, {"a", "b"}, {"a\x00"}, {"\xff"}} {
				for _, counts := range [][]string{nil, {"0"}, {" -3 "}, {"2147483647"}, {"2147483648"}, {"2x"}, {"1", "2"}} {
					values := url.Values{"edit[title]": titles, "edit[count]": counts, "edit[secret]": {"submitted secret"}}
					row, err := edit.Apply(old, values)
					f, input := bind(web.Paths("/items").Form(7), old, formRequest(values))
					got, n := input.Title, input.Count
					if input.Secret != "" || len(f.Fields) != 2 {
						t.Fatal("unselected control disclosed data", f)
					}
					valid := f.OK()
					if (err != nil && row != old) || row.Secret != old.Secret || valid != (err == nil && counts != nil) {
						t.Fatalf("%q %q: row=%+v err=%v form=%+v", titles, counts, row, err, f)
					}
					if valid && (n != row.Count || titles != nil && got != row.Title || titles == nil && (got != "" || row.Title != old.Title)) {
						t.Fatalf("%q %q: %q %d %+v", titles, counts, got, n, row)
					}
					if f.Fields[0].Name != "edit[title]" || f.Fields[0].ID != "edit-title" || f.Fields[1].Value != values.Get("edit[count]") {
						t.Fatal(f.Fields)
					}
				}
			}
		})
	}
	if params.Permit(title, title).Err() == nil {
		t.Fatal("duplicate selection accepted")
	}
}

func TestEditorPath(t *testing.T) {
	const items web.Paths = "/shops/blue%20sky/items"
	for _, tc := range []struct {
		want   string
		target web.FormTarget
	}{
		{"/shops/blue%20sky/items/new", items.Form(0)},
		{"/shops/blue%20sky/items/7/edit", items.Form(7)},
		{"/new", web.FormTarget{Action: "/"}},
		{"/items/new", web.FormTarget{Action: "/items/"}},
	} {
		for _, tail := range []string{"", "?next=%2Fitems&tag=a+b#name", "#name?label"} {
			f := tc.target
			f.Action += tail
			if got := f.EditorPath(); got != tc.want+tail {
				t.Errorf("%q: got %q, want %q", f.Action, got, tc.want+tail)
			}
		}
	}
	for _, action := range rejected {
		if got := (web.FormTarget{Action: action}).EditorPath(); got != "" {
			t.Errorf("invalid action %q gave %q", action, got)
		}
	}
}

func TestControllerSubmissions(t *testing.T) {
	if got, err := new(web.Controller).FormFor(web.Paths("/items").Form(7)); err == nil || got != (web.Submission{}) {
		t.Fatal("accepted a resource form without a token")
	}
	h := web.FormProtection{}.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := web.Controller{Request: r}
		token := web.Token(r)
		if token == "" || c.CSRFToken() != token {
			t.Fatal("controller lost the request token")
		}
		if _, err := c.FormFor(nil); err == nil {
			t.Fatal("accepted a missing form")
		}
		var missing *web.Form[struct{}]
		if _, err := c.FormFor(missing); err == nil {
			t.Fatal("accepted a nil bound form")
		}
		for _, target := range rejected {
			if got, err := c.FormFor(web.FormTarget{Action: target}); err == nil || got != (web.Submission{}) {
				t.Fatalf("accepted resource form for %q", target)
			}
			if body, err := c.ButtonTo("Buy", target, "POST"); err == nil || body != "" {
				t.Fatalf("rendered button for %q", target)
			}
			if sub, err := c.Submission(target, "POST"); err == nil || sub.Hidden != "" {
				t.Fatalf("rendered submission for %q", target)
			}
		}
		for _, id := range []int64{0, 7} {
			f := web.NewForm[struct{}]("item", "/items", id, nil)
			button, err := c.ButtonTo("Save", f.Action, f.Method())
			if err != nil {
				t.Fatal(err)
			}
			parsed := parseButton(t, string(button))
			if parsed.action != f.Action || parsed.values.Get("authenticity_token") != token {
				t.Fatal("button lost its action or request token")
			}
			submission, err := c.Submission(f.Action, f.Method())
			if err != nil {
				t.Fatal(err)
			}
			if got, formForErr := c.FormFor(f); formForErr != nil || got != submission {
				t.Fatal("bound form target changed", got, formForErr)
			}
			type editor struct{ web.FormTarget }
			edit := editor{web.Paths("/items").Form(id)}
			edit.Action += "?locale=fr-CA"
			if got, formForErr := c.FormFor(edit); formForErr != nil || got.Action != submission.Action+"?locale=fr-CA" || got.Hidden != submission.Hidden {
				t.Fatal("custom editor lost its target or method", got, formForErr)
			}
			upload, err := submission.WithFiles()
			if err != nil || !upload.Multipart || submission.Multipart || upload.Action != submission.Action || upload.Hidden != submission.Hidden || upload.Method != submission.Method {
				t.Fatal("upload changed the action, method or hidden fields", err)
			}
			hidden := string(submission.Hidden)
			if submission.Method != "post" || !strings.Contains(hidden, "authenticity_token") || strings.Contains(hidden, `name="_method"`) != (id != 0) || strings.Contains(hidden, `value="PATCH"`) != (id != 0) {
				t.Fatal(submission)
			}
		}
		read, err := c.Submission("/items", "GET")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := read.WithFiles(); err == nil {
			t.Fatal("accepted a GET upload")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "/items", nil))
	if w.Code != http.StatusNoContent {
		t.Fatal(w.Code)
	}
}

func TestCheckbox(t *testing.T) {
	type item struct {
		Active bool `db:"active" form:"active" label:"Active"`
	}
	bind := web.RecordForm[item, item]("item")
	for _, test := range []struct {
		raw            url.Values
		valid, checked bool
	}{
		{nil, true, true},
		{url.Values{}, false, false},
		{url.Values{"item[active]": {"0"}}, true, false},
		{url.Values{"item[active]": {"0", "1"}}, true, true},
		{url.Values{"item[active]": {"1"}}, false, false},
		{url.Values{"item[active]": {"1", "0"}}, false, false},
		{url.Values{"item[active]": {"0", "0"}}, false, false},
		{url.Values{"item[active]": {"0", "1", "1"}}, false, false},
	} {
		f, input := bind(web.Paths("/items").Form(7), item{Active: true}, formRequest(test.raw))
		checked := input.Active
		if checked != test.checked || f.OK() != test.valid || !test.valid && (len(f.Issues) != 1 || f.Issues[0].Code != "invalid_checkbox") {
			t.Fatalf("%#v: %+v", test, f)
		}
		var out bytes.Buffer
		if err := renderFields(&out, f, false); err != nil {
			t.Fatal(err)
		}
		html := out.String()
		hidden := strings.Index(html, `name="item[active]" value="0"`)
		box := strings.Index(html, `name="item[active]" type="checkbox" value="1"`)
		if hidden < 0 || box <= hidden || strings.Contains(html, " checked") != test.checked || strings.Contains(html, `aria-invalid="true"`) == test.valid {
			t.Fatalf("%#v: %s", test, html)
		}
	}
}

// A choice without a column binds, redisplays and rejects like the others.
// Leaving it out means no, so a form that never offered it still saves.
func TestFormCheckbox(t *testing.T) {
	type item struct {
		Name string `db:"name" form:"name" label:"Name"`
	}
	bind := web.RecordForm[item, item]("item")
	for _, test := range []struct {
		raw            []string
		initial        bool
		valid, checked bool
	}{
		{nil, true, true, false},
		{[]string{"0"}, true, true, false},
		{[]string{"0", "1"}, false, true, true},
		{[]string{"yes"}, false, false, false},
		{[]string{"1", "0"}, false, false, false},
	} {
		raw := url.Values{"item[name]": {"Tea"}}
		if test.raw != nil {
			raw["item[notify]"] = test.raw
		}
		f, _ := bind(web.Paths("/items").Form(7), item{}, formRequest(raw))
		if got := f.Checkbox("notify", "Notify subscribers", test.initial); got != test.checked || f.OK() != test.valid {
			t.Fatalf("%+v: checked %t, form %+v", test, got, f)
		}
		field, err := f.Field("notify")
		if err != nil || field.Checked != test.checked || field.Name != "item[notify]" || field.ID != "item-notify" || (field.Error == "") != test.valid {
			t.Fatalf("%+v: %+v, %v", test, field, err)
		}
	}
	f, _ := bind(web.Paths("/items").Form(7), item{Name: "Tea"}, nil)
	if !f.Checkbox("notify", "Notify subscribers", true) {
		t.Fatal("ignored the initial choice")
	}
	f, _ = bind(web.Paths("/items").Form(7), item{}, formRequest(url.Values{"item[name]": {"Tea"}, "item[notify][x]": {"1"}}))
	if f.Checkbox("notify", "Notify subscribers", false) || f.OK() {
		t.Fatal("accepted a nested choice")
	}
	for _, bad := range [][2]string{{"name", "Name"}, {"notify", "Again"}, {"a[b]", "Nested"}, {"other", ""}} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("accepted %q", bad)
				}
			}()
			f.Checkbox(bad[0], bad[1], false)
		}()
	}
}

// Campfire settings use the hidden zero and checked one convention.
// Compare the controls a browser submits and the value each app reads.
func TestRailsCheckbox(t *testing.T) {
	const ruby = `
require "action_view"
require "action_dispatch"
require "nokogiri"
require "json"
view = ActionView::Base.empty
setting = Struct.new(:active)
def controls(markup)
  Nokogiri::HTML.fragment(markup).css("input").map do |input|
    [input["type"], input["name"], input["value"], input.key?("checked"), input["autocomplete"]]
  end
end
JSON.parse(STDIN.read).each do |initial, markup|
  rails = view.checkbox("setting", "active", object: setting.new(initial))
  fields = controls(rails)
  abort "#{rails} differs from #{markup}" unless fields == controls(markup)
  pairs = fields.filter_map { |type, name, value, checked| [name, value] if type == "hidden" || checked }
  env = Rack::MockRequest.env_for("/", method: "POST", input: URI.encode_www_form(pairs),
    "CONTENT_TYPE" => "application/x-www-form-urlencoded")
  actual = ActionDispatch::Request.new(env).POST.fetch(:setting).fetch(:active)
  puts actual
end
`
	type setting struct {
		Active bool `db:"active" form:"active" label:"Active"`
	}
	bind := web.RecordForm[setting, setting]("setting")
	var cases [][2]any
	var checked strings.Builder
	for _, initial := range []*bool{nil, new(false), new(true)} {
		f, _ := bind(web.Paths("/settings").Form(0), setting{initial != nil && *initial}, nil)
		var b bytes.Buffer
		if err := renderFields(&b, f, false); err != nil {
			t.Fatal(err)
		}
		values := url.Values{"setting[active]": {"0"}}
		if f.Fields[0].Checked {
			values.Add("setting[active]", "1")
		}
		edit, next := bind(web.Paths("/settings").Form(0), setting{}, &http.Request{PostForm: values})
		if !edit.OK() {
			t.Fatal(edit.Issues)
		}
		cases = append(cases, [2]any{initial, b.String()})
		if next.Active {
			checked.WriteString("1\n")
		} else {
			checked.WriteString("0\n")
		}
	}
	var input bytes.Buffer
	if err := json.NewEncoder(&input).Encode(cases); err != nil {
		t.Fatal(err)
	}
	out := testcases.RailsFixture(t, []string{"actionview", "activesupport", "actionpack"}, &input, "-e", ruby)
	if checked.String() != string(out) {
		t.Fatalf("submitted checkbox values: Grail %q Rails %q", checked.String(), out)
	}
}

type delivery struct {
	Day time.Time `db:"day" form:"day" label:"Day"`
}

var deliveryFields = web.RecordForm[delivery, delivery]("delivery")

func TestDateControl(t *testing.T) {
	for _, raw := range [][]string{nil, {""}, {"2023-02-29"}, {"2024-02-29", "2024-02-29"}, {"2024-02-29"}} {
		f, edit := deliveryFields(web.Paths("/deliveries").Form(1), delivery{Day: time.Unix(1, 0)}, formRequest(url.Values{"delivery[day]": raw}))
		got := edit.Day
		valid := f.OK()
		ok := len(raw) == 1 && raw[0] == "2024-02-29"
		var want time.Time
		if ok {
			want = time.Date(2024, 2, 29, 0, 0, 0, 0, time.UTC)
		}
		if !ok {
			code := "invalid_date"
			if len(raw) > 1 {
				code = "multiple"
			}
			if len(f.Issues) != 1 || f.Issues[0].Code != code {
				t.Fatal(raw, f.Issues)
			}
		}
		if valid != ok || got != want {
			t.Fatal(raw, got, f)
		}
		field := f.Fields[0]
		if len(raw) > 0 && field.Value != raw[0] {
			t.Fatal(field)
		}
		if (field.Kind == "date") != (ok || field.Value == "") {
			t.Fatal(raw, got, f)
		}
	}
}

func TestRailsDateField(t *testing.T) {
	const ruby = `
require "active_support"
require "action_view"
view = ActionView::Base.empty
[DateTime.new(2024,2,29,0,30,0,"+14:00"), DateTime.new(2024,2,29,23,30,0,"-08:00")].each do |day|
  view.assign("delivery" => Struct.new(:day).new(day))
  puts view.date_field("delivery", "day")
end`
	out := testcases.RailsFixture(t, []string{"actionpack", "activesupport", "actionview"}, nil, "-e", ruby)
	for _, offset := range []int{14, -8} {
		hour := 0
		if offset < 0 {
			hour = 23
		}
		f, _ := deliveryFields(web.Paths("/deliveries").Form(1), delivery{Day: time.Date(2024, 2, 29, hour, 30, 0, 0, time.FixedZone("", offset*3600))}, nil)
		var b bytes.Buffer
		if err := renderFields(&b, f, false); err != nil {
			t.Fatal(err)
		}
		for _, attr := range []string{`type="date"`, `name="delivery[day]"`, `value="2024-02-29"`} {
			if !strings.Contains(b.String(), attr) || bytes.Count(out, []byte(attr)) != 2 {
				t.Fatal(b.String(), string(out))
			}
		}
	}
}

// Campfire's room editor uses hidden and checked user_ids[] controls.
// Compare the request body with Action Dispatch before the app decides
// whether to allow an empty room or collapse duplicate memberships.
func TestRailsFormIDs(t *testing.T) {
	const ruby = `
require "active_support"
require "action_dispatch"
require "json"
puts JSON.generate(STDIN.each_line.map do |line|
  env = Rack::MockRequest.env_for("/?user_ids%5B%5D=42", method: "POST",
    input: line.chomp, "CONTENT_TYPE" => "application/x-www-form-urlencoded")
  ActionDispatch::Request.new(env).POST.fetch(:user_ids, []).map { |id| Integer(id, 10) }
end)
`
	var bodies []string
	controls := []string{"8", "2", "8", "9223372036854775807"}
	for mask := 0; mask < 1<<len(controls); mask++ {
		form := url.Values{"room[name]": {"Design & research"}}
		for i, id := range controls {
			if mask&(1<<i) != 0 {
				form.Add("user_ids[]", id)
			}
		}
		bodies = append(bodies, form.Encode())
	}
	out := testcases.RailsFixture(t, []string{"actionpack", "activesupport"}, strings.NewReader(strings.Join(bodies, "\n")), "-e", ruby)
	var want [][]int64
	if err := json.Unmarshal(out, &want); err != nil || len(want) != len(bodies) || len(want[len(want)-1]) != len(controls) {
		t.Fatal(err, string(out))
	}
	for i, body := range bodies {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/?user_ids%5B%5D=42", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		if got, err := web.FormIDs(r, "user_ids[]"); err != nil || !slices.Equal(got, want[i]) {
			t.Errorf("body %q returned %v, %v, Rails returned %v", body, got, err, want[i])
		}
	}
}

func formRequest(values url.Values) *http.Request {
	if values == nil {
		return nil
	}
	return &http.Request{PostForm: values}
}

func TestBoundEmptySubmission(t *testing.T) {
	type item struct {
		Title string `db:"title" form:"title" label:"Title"`
		Count int32  `db:"count" form:"count" label:"Count"`
	}
	r := httptest.NewRequestWithContext(t.Context(), "POST", "/items?item[title]=query&item[count]=3", nil)
	r.Form = r.URL.Query()
	f, in := web.RecordForm[item, item]("item")(web.Paths("/items").Form(0), item{Title: "old", Count: 7}, r)
	if got := in.Title; got != "" {
		t.Fatalf("missing title = %q", got)
	}
	if f.OK() || len(f.Issues) != 1 || f.Issues[0].Field != "count" {
		t.Fatal(f.Issues)
	}
}
