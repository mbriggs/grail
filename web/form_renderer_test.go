package web_test

import (
	"context"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mbriggs/grail/helper"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

type styledController struct{ web.Controller }

// This application gives each input a class and wraps each row.
func (c *styledController) Helpers() styledHelper {
	page := c.Controller.Helpers()
	page.RequestHelpers = page.WithRenderer(func(c web.Control) (template.HTML, error) {
		if c.IsInput() {
			c.Class = []any{"input", c.Class}
		}
		tag, err := c.HTML()
		if c.Kind == "row" {
			tag = "<section>" + tag + "</section>"
		}
		return tag, err
	})
	return styledHelper{page}
}

func (*styledController) Plain() web.ControlRenderer { return web.Control.HTML }

type styledHelper struct{ web.PageHelper }

// CardFormBlock yields a builder with a control of the application's own.
func (h styledHelper) CardFormBlock(action string, body func(cardForm) (template.HTML, error)) (template.HTML, error) {
	return h.FormTagBlock(action, web.PlainFormOptions{Scope: "card"}, func(f web.FormBuilder) (template.HTML, error) {
		return body(cardForm{f})
	})
}

type cardForm struct{ web.FormBuilder }

func (cardForm) IconBlock(name string, block helper.Block) (template.HTML, error) {
	body, err := block()
	if err != nil {
		return "", err
	}
	return helper.Element("label", body, helper.Attrs{Class: name})
}

func styledPage(t *testing.T, source string, status int) (string, error) {
	t.Helper()
	const view web.View[*styledController, builderPage] = "cards/new"
	views, err := web.LoadViews(fstest.MapFS{"cards/new.html.grail": {Data: []byte(source)}}, view)
	if err != nil {
		return "", err
	}
	mux := http.NewServeMux()
	web.NewRoutes(mux).Resources("cards", "id", web.BindActions(styledController{web.Controller{Views: views}}, web.Methods[*styledController]{
		New: func(c *styledController, _ context.Context) (web.Response, error) {
			f, _ := builderFields(web.Paths("/cards").Form(0), builderReview{Author: "Ada", Public: true}, nil)
			body, renderErr := view.Render(views.Snapshot(), c, builderPage{Form: f, Twice: []web.Option{{Value: "2"}}})
			err = renderErr
			if renderErr != nil {
				return nil, renderErr
			}
			return func(w http.ResponseWriter) error {
				w.Header().Set("Content-Type", "text/html")
				_, writeErr := w.Write([]byte(body))
				return writeErr
			}, nil
		},
	}))
	handler, appErr := web.App{}.Handler(mux)
	if appErr != nil {
		t.Fatal(appErr)
	}
	w := webtest.New(t, handler, "http://shop.example")
	request := webtest.Form(t, "GET", "/cards/new?return_to=%2Froom", nil)
	response := w.Do(request, status)
	return response.Body.String(), err
}

func TestControlRenderer(t *testing.T) {
	t.Parallel()
	page, err := styledPage(t, `{% FormWith(data) do |f| %}
{{ f.TextField("author", class: "large") }}{{ f.CheckBox("public") }}{{ f.Row("rating") }}{% end %}
{% FormWith(data, renderer: view.Plain()) do |f| %}{{ f.TextArea("body") }}{% end %}
{% CardForm("/cards") do |f| %}{% f.Icon("pin") do %}{{ f.TextField("name", value: "a <b>") }}{% end %}{% end %}`, 200)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, page,
		`value="Ada" id="review-author" class="input large">`,
		`<input name="review[public]" type="checkbox" value="1" checked="checked" id="review-public">`,
		`<section><div class="field"><label for="review-rating">Rating</label><input name="review[rating]" type="text" value="0" inputmode="numeric" id="review-rating" class="input"></div></section>`,
		`<textarea name="review[body]" id="review-body">`,
		`<label class="pin"><input name="card[name]" type="text" value="a &lt;b&gt;" id="card-name" class="input"></label>`)
}

func TestPlainForm(t *testing.T) {
	t.Parallel()
	page, err := styledPage(t, `{% FormTag("/cards", method: "patch", scope: "user", multipart: true, renderer: view.Plain()) do |f| %}
{{ f.Label("email_address") }}{{ f.EmailField("email_address", value: "a@b.example") }}{{ f.PasswordField("password", value: "secret") }}
{{ f.CheckBox("admin", checked: data.ID == 0) }}{{ f.CheckBox("room_ids[]", value: 7, checked: true) }}{{ f.CheckBox("room_ids[]", value: 8) }}
{{ f.RadioButton("theme", "dark", checked: true) }}{{ f.FileField("avatar") }}{{ f.HiddenField("token", value: 4) }}{{ HiddenFieldTag("version", 3) }}
{% f.Submit(name: "go", value: 1) do %}<b>Go</b>{% end %}{% end %}
{% FormTag("/session", return_to: "/") do %}<button>Sign in</button>{% end %}
{% Fields(scope: "filter") do |f| %}{{ f.SearchField("q", value: "tea") }}{% end %}`, 200)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, page,
		`<form action="/cards" method="post" enctype="multipart/form-data">`, `<input name="_method" type="hidden" value="PATCH">`,
		`<label for="user-email_address">Email address</label><input name="user[email_address]" type="email" value="a@b.example" id="user-email_address">`,
		`<input type="hidden" name="user[admin]" value="0" autocomplete="off"><input name="user[admin]" type="checkbox" value="1" checked="checked" id="user-admin">`,
		`<input name="user[room_ids][]" type="checkbox" value="7" checked="checked" id="user-room_ids_7"><input name="user[room_ids][]" type="checkbox" value="8" id="user-room_ids_8">`,
		`type="radio" value="dark"`, `<input type="file" name="user[avatar]" id="user-avatar">`,
		`<input type="hidden" name="user[token]" value="4"><input type="hidden" name="version" value="3">`,
		`<button type="submit" name="go" value="1"><b>Go</b></button>`,
		`name="return_to" value="/room"`,
		`<input name="filter[q]" type="search" value="tea" id="filter-q" class="input">`)
	if strings.Contains(page, "secret") {
		t.Error("a password was written into the page")
	}
}

// A renderer may disable or replace a control without changing what it submits.
func TestReplacedControls(t *testing.T) {
	t.Parallel()
	page, err := styledPage(t, `{% FormWith(data, renderer: view.Replace()) do |f| %}{{ f.CheckBox("public") }}
{{ f.RadioButtons("category_id", data.Twice) }}{{ f.NumberField("rating", min: 1) }}{% end %}`, 200)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, page,
		`<input type="hidden" name="review[public]" value="0" autocomplete="off" disabled="disabled"><input name="review[public]" type="checkbox" value="1" checked="checked" id="review-public" disabled="disabled">`,
		`<label for="review-category_id_1" class="choice">radio=2 </label>`, "number min=1 0")
}

func (*styledController) Replace() web.ControlRenderer {
	return func(c web.Control) (template.HTML, error) {
		switch c.Kind {
		case "checkbox":
			c.Disabled = true
		case "label":
			c.Class = "choice"
		case "radio":
			return helper.Base{}.SafeJoin([]string{"radio=", c.Attribute("value")}, "")
		case "number":
			return helper.Base{}.SafeJoin([]string{"number min=" + c.Attribute("min"), c.Attribute("value")}, " ")
		}
		return c.HTML()
	}
}

type kindRecord struct {
	Day   time.Time `db:"day"`
	At    time.Time `db:"at"`
	Email string    `db:"email"`
	Notes string    `db:"notes"`
	Total string    `db:"total"`
	Key   string    `db:"key"`
	Shelf string    `db:"shelf"`
	ID    int64     `db:"id"`
	Count int64     `db:"count"`
	On    bool      `db:"on"`
}

type kindInput struct {
	Day   time.Time `form:"day" label:"Day"`
	At    time.Time `form:"at" label:"At" control:"timestamp"`
	Email string    `form:"email" label:"Email" control:"email"`
	Notes string    `form:"notes" label:"Notes" control:"textarea"`
	Total string    `form:"total" label:"Total" control:"decimal"`
	Key   string    `form:"key" label:"Key" control:"uuid"`
	Shelf string    `form:"shelf" label:"Shelf"`
	Count int64     `form:"count" label:"Count"`
	On    bool      `form:"on" label:"On"`
}

// Each kind of field gets the control a generated form would give it.
func TestControlKinds(t *testing.T) {
	t.Parallel()
	bind := web.RecordForm[kindRecord, kindInput]("kind")
	at := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	record := kindRecord{Day: at.Truncate(24 * time.Hour), At: at, Email: "a@b.example", Notes: "n", Total: "1.50", Shelf: "b", Count: 3, On: true}
	render := func(form web.Form[kindRecord]) string {
		t.Helper()
		if err := form.Select(model.Field[kindRecord, string]("shelf"), []web.Option{{Value: "a", Label: "A"}, {Value: "b", Label: "B"}}); err != nil {
			t.Fatal(err)
		}
		c := &web.Controller{Request: webtest.Form(t, "GET", "/kinds", nil)}
		body, err := c.Helpers().FieldsForBlock(form, web.FieldsOptions{}, web.FormBuilder.Rows)
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	form, _ := bind(web.Paths("/kinds").Form(1), record, nil)
	contains(t, render(form),
		`name="kind[day]" type="date" value="2026-02-03"`, `name="kind[at]" type="datetime-local" value="2026-02-03T04:05:06" step="any"`,
		`name="kind[email]" type="email" value="a@b.example"`, `<textarea name="kind[notes]" id="kind-notes">`,
		`value="1.50" inputmode="decimal"`, `pattern="`+model.UUIDPattern+`"`,
		`<option value="b" selected="selected">B</option>`, `value="3" inputmode="numeric"`, `type="checkbox" value="1" checked="checked"`)
	form, _ = bind(web.Paths("/kinds").Form(1), record, &http.Request{PostForm: url.Values{"kind[at]": {"soon"}}})
	contains(t, render(form), `name="kind[at]" type="text" value="soon" id="kind-at"`)
}

func TestRowAroundControl(t *testing.T) {
	t.Parallel()
	page, err := styledPage(t, `{% FormTag("/session") do |f| %}{% f.Row("email", text: "Login") do %}{{ f.EmailField("email", required: true) }}{% end %}{% end %}`, 200)
	if err != nil {
		t.Fatal(err)
	}
	row, err := styledPage(t, `{% FormTag("/session") do |f| %}{{ f.Row("email") }}{% end %}`, 200)
	if err != nil {
		t.Fatal(err)
	}
	if named, err := styledPage(t, `{% FormTag("/session") do |f| %}{{ f.Row("email", text: "Login") }}{% end %}`, 200); err != nil || !strings.Contains(named, ">Login</label>") || strings.Contains(named, `text="`) {
		t.Error("the label of a one-line row", named, err)
	}
	same := strings.NewReplacer(">Login<", ">Email<", `type="email"`, `type="text"`, ` required="required"`, "").Replace(page)
	_, same, _ = strings.Cut(same, "<section>")
	_, row, _ = strings.Cut(row, "<section>")
	if same == "" || same != row {
		t.Fatalf("%s\nwant the same row as\n%s", page, row)
	}
}

func TestRowKeepsLabelAndError(t *testing.T) {
	t.Parallel()
	bind := web.RecordForm[kindRecord, kindInput]("kind")
	form, _ := bind(web.Paths("/kinds").Form(1), kindRecord{}, &http.Request{PostForm: url.Values{"kind[count]": {"five"}}})
	c := &web.Controller{Request: webtest.Form(t, "GET", "/kinds", nil)}
	body, err := c.Helpers().FieldsForBlock(form, web.FieldsOptions{}, func(f web.FormBuilder) (template.HTML, error) {
		return f.RowBlock("count", web.RowBlockOptions{LabelOptions: web.LabelOptions{For: "units"}}, func() (template.HTML, error) {
			return f.NumberField("count", web.InputOptions{Attrs: helper.Attrs{ID: "units"}})
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	contains(t, string(body), `<label for="units">`, `value="five" id="units"`, `aria-describedby="units-error"`, `<p id="units-error"`)

	var value string
	rows := web.FieldsOptions{Renderer: func(c web.Control) (template.HTML, error) {
		if c.Kind == "row" {
			value = c.Field.Value
		}
		return c.HTML()
	}}
	if _, err := c.Helpers().FieldsBlock(rows, func(f web.FormBuilder) (template.HTML, error) {
		return f.Row("name", web.RowOptions{InputOptions: web.InputOptions{Value: "Ada"}})
	}); err != nil || value != "Ada" {
		t.Fatalf("row renderer saw %q, %v", value, err)
	}
}

func rowForm(t *testing.T, form web.BoundForm, renderer web.ControlRenderer, body func(web.FormBuilder) (template.HTML, error)) string {
	t.Helper()
	c := &web.Controller{Request: webtest.Form(t, "GET", "/kinds", nil)}
	html, err := c.Helpers().FieldsForBlock(form, web.FieldsOptions{Renderer: renderer}, body)
	if err != nil {
		t.Fatal(err)
	}
	return string(html)
}

func rejectedKind() web.Form[kindRecord] {
	bind := web.RecordForm[kindRecord, kindInput]("kind")
	form, _ := bind(web.Paths("/kinds").Form(1), kindRecord{}, &http.Request{PostForm: url.Values{"kind[count]": {"five"}}})
	return form
}

func TestRowHint(t *testing.T) {
	t.Parallel()
	form := rejectedKind()
	given := map[string]any{"describedby": "extra"}
	got := rowForm(t, form, nil, func(f web.FormBuilder) (template.HTML, error) {
		return f.Row("count", web.RowOptions{Hint: "Whole <numbers>", InputOptions: web.InputOptions{Attrs: helper.Attrs{ID: "units", Aria: given}}})
	})
	contains(t, got, `<label for="units">`, `aria-describedby="extra units-hint units-error"`, `aria-invalid="true"`,
		`<p id="units-hint" class="hint">Whole &lt;numbers&gt;</p><p id="units-error"`)
	if len(given) != 1 {
		t.Error("changed the caller's attributes", given)
	}

	page, err := styledPage(t, `{% FormTag("/session") do |f| %}{% f.Row("email", text: "Login", hint: LinkTo("Help", "/help")) do %}{{ f.EmailField("email") }}{{ f.TextField("name") }}{% end %}{{ f.TextField("email") }}{{ f.Row("name", hint: " ") }}{% end %}`, 200)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, page, `>Login</label>`, `aria-describedby="email-hint"`, `<p id="email-hint" class="hint"><a href="/help">Help</a></p>`)
	if strings.Count(page, "aria-describedby") != 1 || strings.Contains(page, "name-hint") {
		t.Error("a hint reached another control, or outlived its row", page)
	}
}

// A page that repeats a form gives each row an ID, and its messages must follow.
func TestRepeatedRows(t *testing.T) {
	t.Parallel()
	form := rejectedKind()
	got := rowForm(t, form, nil, func(f web.FormBuilder) (template.HTML, error) {
		var out template.HTML
		for _, id := range []string{"first", "second"} {
			row, err := f.RowBlock("count", web.RowBlockOptions{Hint: "H", LabelOptions: web.LabelOptions{For: id}}, func() (template.HTML, error) {
				return f.TextField("count", web.InputOptions{})
			})
			if err != nil {
				return "", err
			}
			out += row
		}
		plain, err := f.Row("count", web.RowOptions{Hint: "H"})
		return out + plain, err
	})
	for _, id := range []string{"first", "second", "kind-count"} {
		contains(t, got, `aria-describedby="`+id+`-hint `+id+`-error"`, `<p id="`+id+`-hint"`, `<p id="`+id+`-error"`, `<label for="`+id+`"`, ` id="`+id+`"`)
	}
}

func TestFieldValue(t *testing.T) {
	t.Parallel()
	page, err := styledPage(t, `{% FormTag("/x") do |f| %}{{ f.Field("size", value: "L").Value }}!{% end %}`, 200)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, page, "L!")
	form := rejectedKind()
	rowForm(t, form, nil, func(f web.FormBuilder) (template.HTML, error) {
		if _, err := f.Field("count", web.FieldOptions{Value: "9"}); err == nil || !strings.Contains(err.Error(), "cannot replace what the form holds") {
			t.Error(err)
		}
		return "", nil
	})
}

func TestHintReach(t *testing.T) {
	t.Parallel()
	page, err := styledPage(t, `{% FormTag("/x", multipart: true) do |f| %}{% f.Row("logo", hint: "PNG only") do %}{{ f.FileField("logo") }}{% end %}`+
		`{% f.Row("size", hint: "Outer") do %}{{ f.Row("size") }}{% end %}{% end %}`, 200)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, page, `aria-describedby="logo-hint"`)
	if strings.Count(page, "Outer") != 1 || strings.Contains(page, `"size-hint size-hint"`) {
		t.Error("an inner row repeated the outer hint", page)
	}
}

func TestCustomControl(t *testing.T) {
	t.Parallel()
	form := rejectedKind()
	if err := form.Select(model.Field[kindRecord, string]("shelf"), []web.Option{{Value: "a", Label: "A"}}); err != nil {
		t.Fatal(err)
	}
	got := rowForm(t, form, nil, func(f web.FormBuilder) (template.HTML, error) {
		return f.RowBlock("count", web.RowBlockOptions{Hint: "Pick one"}, func() (template.HTML, error) {
			field, err := f.Field("count")
			if err != nil {
				return "", err
			}
			return helper.Element("input", "", field.Attrs(helper.Attrs{Class: "combobox"}), "name", field.Name, "value", field.Value)
		})
	})
	contains(t, got, `<input name="kind[count]" value="five" id="kind-count" class="combobox"`, `aria-describedby="kind-count-hint kind-count-error"`)

	fresh, _ := web.RecordForm[kindRecord, kindInput]("kind")(web.Paths("/kinds").Form(0), kindRecord{}, nil)
	rowForm(t, form, nil, func(f web.FormBuilder) (template.HTML, error) {
		shelf, err := f.Field("shelf")
		if err != nil || len(shelf.Choices()) != 2 || shelf.Choices()[1].Value != "a" || shelf.Label != "Shelf" || !shelf.Unset() {
			t.Error(shelf, err)
		}
		shelf.Choices()[1].Value = "changed"
		if again, _ := f.Field("shelf"); again.Choices()[1].Value != "a" {
			t.Error("a component changed the form's choices")
		}
		if _, err := f.Field("missing"); err == nil {
			t.Error("found a field the form does not declare")
		}
		return "", nil
	})
	rowForm(t, fresh, nil, func(f web.FormBuilder) (template.HTML, error) {
		if count, err := f.Field("count"); err != nil || count.Value != "0" || !count.Unset() {
			t.Error("a new number should count as unset", count, err)
		}
		return "", nil
	})
	if !slices.ContainsFunc(fresh.Fields, func(f web.Field) bool { return f.Label == "Count" && f.Unset() }) {
		t.Error("the form's own list disagrees")
	}
	if count, _ := fresh.Field("count"); !count.Unset() {
		t.Error("the form and its builder disagree")
	}
	if err := fresh.Select(model.Field[kindRecord, int64]("count"), []web.Option{{Value: "0", Label: "None"}}); err != nil {
		t.Fatal(err)
	}
	if count, _ := fresh.Field("count"); count.Unset() {
		t.Error("zero is one of the choices")
	}
	saved, _ := web.RecordForm[kindRecord, kindInput]("kind")(web.Paths("/kinds").Form(1), kindRecord{}, nil)
	rowForm(t, saved, nil, func(f web.FormBuilder) (template.HTML, error) {
		if count, _ := f.Field("count"); count.Unset() {
			t.Error("a saved zero is a value")
		}
		return "", nil
	})
}

func TestRowParts(t *testing.T) {
	t.Parallel()
	split := func(c web.Control) (template.HTML, error) {
		if c.Kind == "hint" && c.IsInput() {
			t.Error("a hint is no input")
		}
		if c.Kind == "row" {
			if c.Parts.Label+c.Parts.Control+c.Parts.Hint+c.Parts.Error != c.Body {
				t.Error("the parts are not the row", c.Parts, c.Body)
			}
			c.Body = c.Parts.Label + "<div>" + c.Parts.Control + c.Parts.Error + "</div>" + c.Parts.Hint
		}
		return c.HTML()
	}
	got := rowForm(t, rejectedKind(), split, func(f web.FormBuilder) (template.HTML, error) {
		return f.Row("count", web.RowOptions{Hint: "Units"})
	})
	contains(t, got, `</label><div><input `, `</p></div><p id="kind-count-hint" class="hint">Units</p></div>`)
}

func TestFormMistakes(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]string{
		`{% FormWith(data) do |f| %}{{ f.TextField("author", value: "x") }}{% end %}`:      "value: cannot replace",
		`{% FormWith(data) do |f| %}{{ f.CheckBox("public", checked: true) }}{% end %}`:    "checked: and value: cannot replace",
		`{% FormWith(data) do |f| %}{{ f.Row("public", value: "x") }}{% end %}`:            "cannot replace",
		`{% FormTag("/x") do |f| %}{{ f.Errors() }}{{ f.Rows() }}{% end %}`:                "declares its fields",
		`{% FormWith(data) do |f| %}{{ f.Row("nope", hint: "x") }}{% end %}`:               `unknown field "nope"`,
		`{% FormWith(data) do |f| %}{{ f.TextField("author", hint: "x") }}{% end %}`:       `has no option "hint"`,
		`{% FormTag("/x") do |f| %}{{ f.TextField("") }}{% end %}`:                         "needs a name",
		`{% FormTag("/x") do |f| %}{{ f.Submit("") }}{% end %}`:                            "needs a label",
		`{% FormTag("/x", method: "patch", return_to: "/") do |f| %}{% end %}`:             "needs a POST",
		`{% FieldsFor(data, scope: "x") do |f| %}{{ f.TextField("author") }}{% end %}`:     "scope: cannot rename",
		`{% FormTag("/x") do |f| %}{{ f.RadioButton("theme", "a", value: "b") }}{% end %}`: "second argument",
	} {
		if _, err := styledPage(t, source, 500); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", source, err, want)
		}
	}
}

type blankController struct{ web.Controller }

type blankPage struct {
	web.Form[builderReview]
	Colors, Optional []web.Option
}

// Helpers marks the blank choice that Grail added.
func (c *blankController) Helpers() styledHelper {
	page := c.Controller.Helpers()
	page.RequestHelpers = page.WithRenderer(func(c web.Control) (template.HTML, error) {
		if c.Kind != "select" {
			return "", nil
		}
		if c.AddedBlank {
			return template.HTML(c.Field.Name + "+;"), nil //nolint:gosec // Only this test's field names.
		}
		return template.HTML(c.Field.Name + ";"), nil //nolint:gosec // Only this test's field names.
	})
	return styledHelper{page}
}

func TestAddedBlankChoice(t *testing.T) {
	t.Parallel()
	const view web.View[*blankController, blankPage] = "blank/new"
	views, err := web.LoadViews(fstest.MapFS{"blank/new.html.grail": {Data: []byte(`{% FormWith(data) do |f| %}{{ f.Control("category_id") }}{{ f.Select("category_id", data.Optional) }}{% end %}` +
		`{% FormTag("/x") do |f| %}{{ f.Select("unset", data.Colors) }}{{ f.Select("set", data.Colors, value: "red") }}{{ f.Select("prompted", data.Colors, prompt: "Pick one") }}{{ f.Select("own", data.Optional) }}{% end %}`)}}, view)
	if err != nil {
		t.Fatal(err)
	}
	f, _ := builderFields(web.Paths("/cards").Form(0), builderReview{}, nil)
	colors := []web.Option{{Value: "red", Label: "Red"}}
	if selectErr := f.Select(model.Field[builderReview, int64]("category_id"), []web.Option{{Value: "1", Label: "Mugs"}}); selectErr != nil {
		t.Fatal(selectErr)
	}
	page := blankPage{Form: f, Colors: colors, Optional: []web.Option{{Label: "Any"}, colors[0]}}
	mux := http.NewServeMux()
	web.NewRoutes(mux).Resources("cards", "id", web.BindActions(blankController{web.Controller{Views: views}}, web.Methods[*blankController]{
		New: func(c *blankController, _ context.Context) (web.Response, error) {
			return web.Render(c, view, page, 200), nil
		},
	}))
	handler, err := web.App{}.Handler(mux)
	if err != nil {
		t.Fatal(err)
	}
	body := webtest.New(t, handler, "http://shop.example").Get("/cards/new", 200).Body.String()
	contains(t, body, "review[category_id]+;review[category_id];", "unset+;set;prompted+;own;")
}

func TestPlainRadioValue(t *testing.T) {
	t.Parallel()
	const start, end = `{% FormTag("/x") do |f| %}`, `{% end %}`
	body, err := styledPage(t, start+`{{ f.RadioButtons("color", data.Twice, value: "2") }}`+end, 200)
	if err != nil || strings.Count(body, `checked="checked"`) != 1 || strings.Count(body, `type="radio"`) != 1 {
		t.Error(body, err)
	}
	if body, err = styledPage(t, start+`{{ f.RadioButtons("color", data.Twice, value: "") }}`+end, 200); err != nil || strings.Contains(body, "checked") || strings.Count(body, `type="radio"`) != 1 {
		t.Error(body, err)
	}
	if _, err = styledPage(t, `{% FormWith(data) do |f| %}{{ f.RadioButtons("category_id", data.Twice, value: "2") }}{% end %}`, 500); err == nil || !strings.Contains(err.Error(), "value:") {
		t.Error(err)
	}
}
