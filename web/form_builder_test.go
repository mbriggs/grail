package web_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/helper"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

type builderReview struct {
	Author     string `db:"author"`
	Body       string `db:"body"`
	ID         int64  `db:"id"`
	CategoryID int64  `db:"category_id"`
	Rating     int    `db:"rating"`
	Public     bool   `db:"public"`
}

type builderInput struct {
	Author     string `form:"author" label:"Author"`
	Body       string `form:"body" label:"Body" control:"textarea"`
	CategoryID int64  `form:"category_id" label:"Category"`
	Rating     int    `form:"rating" label:"Rating"`
	Public     bool   `form:"public" label:"Public"`
}

var builderFields = web.RecordForm[builderReview, builderInput]("review")

type builderController struct{ web.Controller }

type builderPage struct {
	web.Form[builderReview]
	Categories []web.Option
	Twice      []web.Option
}

const builderView web.View[*builderController, builderPage] = "reviews/new"

func (c *builderController) page(r *http.Request) builderPage {
	f, in := builderFields(web.Paths("/reviews").Form(0), builderReview{Public: true}, r)
	if r != nil {
		var errs model.Errors[builderReview]
		errs.Require(model.Field[builderReview, string]("author"), in.Author, "Author is <required>.")
		if in.Author == "2026-01-02" {
			errs.Add(model.Field[builderReview, string]("author"), "Choose a later day.")
		}
		if in.Author == "2026-02-31" {
			errs.Add(model.Field[builderReview, string]("author"), "No such day.")
			errs.AddBase("closed", "Reviews are <closed>.")
		}
		f.AddErrors(errs)
	}
	return builderPage{Form: f, Twice: []web.Option{{Value: "1", Label: "A"}, {Value: "1", Label: "B"}}, Categories: web.Options([]string{"Mugs & cups", "Plates"}, func(name string) (any, string) {
		return map[string]int64{"Mugs & cups": 1, "Plates": 2}[name], name
	})}
}

func (c *builderController) New(context.Context) (web.Response, error) {
	return web.Render(c, builderView, c.page(nil), 200), nil
}

func (c *builderController) Create(context.Context) (web.Response, error) {
	return web.Render(c, builderView, c.page(c.Request), 422), nil
}

func builderClient(t *testing.T, source string) *webtest.Session {
	t.Helper()
	views, err := web.LoadViews(fstest.MapFS{"reviews/new.html.grail": {Data: []byte(source)}}, builderView)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	web.NewRoutes(mux).Resources("reviews", "id", web.BindActions(builderController{web.Controller{Views: views}}, web.Methods[*builderController]{
		New: (*builderController).New, Create: (*builderController).Create,
	}))
	handler, err := web.App{}.Handler(mux)
	if err != nil {
		t.Fatal(err)
	}
	return webtest.New(t, handler, "http://shop.example")
}

func contains(t *testing.T, page string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(page, part) {
			t.Errorf("missing %s in\n%s", part, page)
		}
	}
}

func TestFormBuilder(t *testing.T) {
	t.Parallel()
	client := builderClient(t, `{% FormWith(data, class: "review", data: {controller: "review"}) do |f| %}
{{ f.Errors() }}{{ f.Label("author") }}{{ f.TextField("author", placeholder: "Your name", autofocus: true, maxlength: 80) }}{{ f.Error("author") }}
{{ f.TextArea("body", rows: 4) }}
{{ f.Select("category_id", data.Categories, prompt: "Choose") }}
{{ f.NumberField("rating", min: 1, max: 5, aria: {describedby: "hint"}) }}
{{ f.CheckBox("public") }}{{ f.Submit("Post", class: "btn") }}{% end %}`)
	first := client.Get("/reviews/new", 200)
	token := webtest.Token(t, first)
	contains(t, first.Body.String(),
		`<form action="/reviews" method="post" class="review" data-controller="review"><input type="hidden" name="authenticity_token"`,
		`<label for="review-author">Author</label>`,
		`<input name="review[author]" type="text" value="" maxlength="80" id="review-author" placeholder="Your name" autofocus="autofocus">`,
		`<textarea name="review[body]" rows="4" id="review-body">`+"\n</textarea>",
		`<option value="" selected="selected">Choose</option><option value="1">Mugs &amp; cups</option>`,
		`<input name="review[public]" type="checkbox" value="1" checked="checked" id="review-public">`,
		`<button type="submit" class="btn">Post</button>`)
	if strings.Contains(first.Body.String(), "alert") {
		t.Error("showed an error before submission")
	}
	again := client.Post("/reviews", url.Values{
		"authenticity_token": {token}, "review[author]": {""}, "review[body]": {"\n<b>\"hi\""}, "review[category_id]": {"9"}, "review[rating]": {"lots"}, "review[public]": {"0"},
	}, 422).Body.String()
	contains(t, again,
		`aria-invalid="true"`, `aria-describedby="review-author-error"`,
		`<p id="review-author-error" role="alert" class="error">Author is &lt;required&gt;.</p>`,
		"<textarea name=\"review[body]\" rows=\"4\" id=\"review-body\">\n\n&lt;b&gt;&quot;hi&quot;</textarea>",
		`<option value="9" selected="selected">9</option>`,
		// A number input would hide the text the visitor has to correct.
		`<input name="review[rating]" type="text" value="lots"`, `aria-describedby="hint review-rating-error"`,
		`<input name="review[public]" type="checkbox" value="1" id="review-public">`)
}

// Mistakes that depend on the form surface on the first request.
func TestFormBuilderUnknownField(t *testing.T) {
	t.Parallel()
	for _, source := range []string{
		`{% FormWith(data) do |f| %}{{ f.TextField("athor") }}{% end %}`,
		`{% FormWith(data) do |f| %}{{ f.CheckBox("author") }}{% end %}`,
		`{% FormWith(data) do |f| %}{{ f.TextField("author", attrs: {value: "x"}) }}{% end %}`,
	} {
		builderClient(t, source).Get("/reviews/new", 500)
	}
	files := fstest.MapFS{"reviews/new.html.grail": {Data: []byte(`{% FormWith(data, attrs: {action: "https://example.org"}) do |f| %}{% end %}`)}}
	if _, err := web.LoadViews(files, builderView); err == nil || !strings.Contains(err.Error(), `"action"`) {
		t.Error("a template replaced the form's action", err)
	}
}

func TestRequestHelpers(t *testing.T) {
	t.Parallel()
	client := builderClient(t, `{{ ButtonTo("Delete <it>", "/reviews/1", method: "delete", class: "danger", form_class: "inline", data: {turbo_confirm: "Sure?"}) }}
{% ButtonTo("/reviews/1/like") do %}<i>like</i>{% end %}
{{ LinkToUnlessCurrent("New", "/reviews/new") }}|{{ LinkToUnlessCurrent("All", "/reviews") }}
{{ CSRFMetaTags() }}{% if CurrentPage("/reviews/new?x=1") %}wrong{% end %}`)
	page := client.Get("/reviews/new", 200).Body.String()
	contains(t, page,
		`<form action="/reviews/1" method="post" class="inline"><input type="hidden" name="authenticity_token"`, `<input name="_method" type="hidden" value="DELETE">`,
		`<button type="submit" class="danger" data-turbo-confirm="Sure?">Delete &lt;it&gt;</button></form>`,
		`<button type="submit"><i>like</i></button>`, "\nNew|<a href=\"/reviews\">All</a>", `<meta name="csrf-token" content="`)
	if strings.Contains(page, "wrong") {
		t.Error("ignored the query")
	}
	builderClient(t, `{{ ButtonTo("x", "https://example.org") }}`).Get("/reviews/new", 500)
}

// Shared HTML must not contain the token of whoever caused the broadcast.
func TestStandaloneHasNoRequestHelpers(t *testing.T) {
	t.Parallel()
	entry := web.View[struct{ helper.Base }, string]("x.html.grail")
	for _, call := range []string{`{{ ButtonTo("x", "/x") }}`, `{{ CSRFMetaTags() }}`} {
		if _, err := web.LoadViews(fstest.MapFS{"x.html.grail": {Data: []byte(call)}}, entry); err == nil || !strings.Contains(err.Error(), "unknown helper") {
			t.Error(call, err)
		}
	}
}

// A browser shows nothing for a date it cannot read, so the visitor would lose
// what they typed. Fall back to a text input then.
func TestFormBuilderControls(t *testing.T) {
	t.Parallel()
	client := builderClient(t, `{% FormWith(data, multipart: true) do |f| %}{{ f.Errors() }}
{{ f.DateField("author") }}|{{ f.DatetimeLocalField("body") }}|{{ f.RangeField("rating", step: 0.5) }}
{{ f.EmailField("body", inputmode: "email", id: "e") }}{{ f.URLField("body", pattern: "h.*", id: "u") }}{{ f.TelephoneField("body", id: "t") }}
{{ f.SearchField("body", id: "s") }}{{ f.ColorField("body", id: "c") }}{{ f.HiddenField("body", id: "h") }}{{ f.PasswordField("body", id: "p") }}
{{ f.Select("category_id", data.Categories, include_blank: true) }}{% end %}`)
	first := client.Get("/reviews/new", 200)
	contains(t, first.Body.String(), `enctype="multipart/form-data"`, `name="review[author]" type="date"`, `name="review[body]" type="datetime-local"`, `<option value="" selected="selected"></option><option value="1">`)
	post := func(author, body, rating, category string) string {
		return client.Post("/reviews", url.Values{
			"authenticity_token": {webtest.Token(t, first)}, "review[author]": {author}, "review[body]": {body}, "review[rating]": {rating}, "review[category_id]": {category},
		}, 422).Body.String()
	}
	good := post("2026-02-03", "2026-02-03T04:05", "4", "2")
	contains(t, good, `type="date" value="2026-02-03"`, `type="datetime-local" value="2026-02-03T04:05"`, `type="range" value="4" step="0.5"`,
		`type="email" value="2026-02-03T04:05" inputmode="email" id="e"`, `type="url"`, `pattern="h.*"`, `type="tel"`, `type="search"`, `type="color"`, `type="hidden" name="review[body]" value="2026-02-03T04:05"`,
		`<input name="review[body]" type="password" id="p">`, `<option value="2" selected="selected">Plates</option>`)
	// The browser can show this date, so keep its date picker.
	contains(t, post("2026-01-02", "2026-02-30T01:00", "4", "2"), `type="date" value="2026-01-02"`, `name="review[body]" type="text" value="2026-02-30T01:00"`)
	bad := post("2026-02-31", "tomorrow", "4", "2")
	contains(t, bad, `<ul role="alert" class="error"><li>Public: Enter a valid checkbox value.</li><li>Reviews are &lt;closed&gt;.</li></ul>`, `name="review[author]" type="text" value="2026-02-31"`, `name="review[body]" type="text" value="tomorrow"`)
}

func TestFormBuilderNumbers(t *testing.T) {
	t.Parallel()
	client := builderClient(t, `{% FormWith(data) do |f| %}{{ f.NumberField("body", id: "n") }}{{ f.RangeField("body", id: "r", min: 1, max: 5) }}
{{ f.RangeField("rating", id: "d") }}{{ f.Label("body", for: "n") }}{{ f.CheckBox("public", disabled: true) }}{% end %}`)
	token := webtest.Token(t, client.Get("/reviews/new", 200))
	for value, kinds := range map[string][2]string{
		"3": {"number", "range"}, "-2.5e1": {"number", "number"}, "9": {"number", "number"}, "3.5": {"number", "number"},
		"NaN": {"text", "text"}, "+1": {"text", "text"}, "Inf": {"text", "text"}, "0x1p3": {"text", "text"}, "1_0": {"text", "text"}, "1e999": {"text", "text"}, "1.": {"text", "text"},
	} {
		page := client.Post("/reviews", url.Values{"authenticity_token": {token}, "review[body]": {value}, "review[author]": {"a"}, "review[rating]": {"500"}}, 422).Body.String()
		contains(t, page, `type="`+kinds[0]+`" value="`+value+`" id="n"`, `type="`+kinds[1]+`" value="`+value+`"`)
		// Without a max, a slider stops at 100.
		contains(t, page, `type="number" value="500" id="d"`, `<label for="n">Body</label>`)
	}
	// A disabled box must not submit the hidden no.
	contains(t, client.Get("/reviews/new", 200).Body.String(), `<input type="hidden" name="review[public]" value="0" autocomplete="off" disabled="disabled">`)
}

func TestFormBuilderSelect(t *testing.T) {
	t.Parallel()
	client := builderClient(t, `{% FormWith(data) do |f| %}{{ f.Select("category_id", data.Categories, prompt: "Choose", aria: {describedby: ["hint", "note"]}) }}{{ f.Select("rating", [], id: "r") }}{% end %}`)
	first := client.Get("/reviews/new", 200)
	contains(t, first.Body.String(), `<select name="review[category_id]" id="review-category_id" aria-describedby="hint note"><option value="" selected="selected">Choose</option>`, `id="r"><option value="" selected="selected"></option></select>`)
	page := client.Post("/reviews", url.Values{"authenticity_token": {webtest.Token(t, first)}, "review[author]": {"a"}, "review[category_id]": {"x"}, "review[rating]": {"0"}}, 422).Body.String()
	contains(t, page, `aria-describedby="hint note review-category_id-error" aria-invalid="true"`, `<option value="x" selected="selected">x</option>`,
		// The visitor chose zero, so keep it.
		`id="r"><option value="0" selected="selected">0</option></select>`)
}

func TestSelectBlankChoice(t *testing.T) {
	t.Parallel()
	source := strings.Replace(`{% FormWith(data) do |f| %}{{ f.Select("category_id", data.Blank, prompt: "Choose") }}{% end %}`, "data.Blank", "data.WithNone()", 1)
	page := builderClient(t, source).Get("/reviews/new", 200).Body.String()
	if strings.Count(page, "selected=") != 1 {
		t.Error("two choices are selected", page)
	}
	builderClient(t, `{% FormWith(data) do |f| %}{{ f.Select("public", data.Categories) }}{% end %}`).Get("/reviews/new", 500)
}

func (p builderPage) WithNone() []web.Option {
	return append([]web.Option{{Label: "None"}}, p.Categories...)
}

func TestCurrentPagePath(t *testing.T) {
	t.Parallel()
	page := builderClient(t, `{% if CurrentPage("") %}blank{% end %}{% if CurrentPage("/reviews/new/") %}slash{% end %}{% if CurrentPage("/reviews/new?a=1/") %}query{% end %}`).Get("/reviews/new?a=1", 200).Body.String()
	if page != "slash" {
		t.Error(page)
	}
}

func TestMoreFormControls(t *testing.T) {
	t.Parallel()
	const source = `{% FormTag("/photos", multipart: true) do |f| %}{{ f.FileField("photo", accept: "image/*", multiple: true) }}{% end %}{% FormWith(data) do |f| %}{{ f.MonthField("author") }}{{ f.WeekField("author") }}{{ f.TimeField("author") }}
{{ f.RadioButtons("category_id", data.Categories, class: "pick") }}{{ f.RadioButton("rating", "0") }}{% end %}`
	client := builderClient(t, source)
	body := client.Get("/reviews/new", 200).Body.String()
	for _, want := range []string{
		`type="month"`, `type="week"`, `type="time"`, `enctype="multipart/form-data"`,
		`<fieldset role="radiogroup" id="review-category_id" class="pick"><legend>Category</legend><label for="review-category_id_1"><input type="radio" value="1" name="review[category_id]" id="review-category_id_1">`, `Mugs &amp; cups</label>`,
		`<input type="file" name="photo" accept="image/*" multiple="multiple" id="photo">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s in %s", want, body)
		}
	}
	if strings.Contains(body, "checked") {
		t.Error("chose for the visitor", body)
	}
	post := func(author string) string {
		return client.Post("/reviews", url.Values{"authenticity_token": {client.GetToken("/reviews/new")}, "review[author]": {author}, "review[category_id]": {"2"}, "review[body]": {"x"}, "review[rating]": {"0"}, "review[public]": {"0", "1"}}, 422).Body.String()
	}
	for value, kinds := range map[string][]string{
		"2026-12": {"month", "text", "text"}, "2026-W52": {"text", "week", "text"}, "09:30": {"text", "text", "time"}, "09:30:15": {"text", "text", "time"}, "2026-13": {"text", "text", "text"}, "2025-W53": {"text", "text", "text"}, "09:30:15.123456": {"text", "text", "text"}, "0000-01": {"text", "text", "text"},
	} {
		page := post(value)
		if strings.Count(page, `name="review[category_id]" checked="checked" id="review-category_id_2"`) != 1 || strings.Count(page, `checked="checked"`) != 2 {
			t.Error("lost a choice", page)
		}
		at := 0
		for _, kind := range kinds {
			next := strings.Index(page[at:], `type="`+kind+`"`)
			if next < 0 {
				t.Errorf("%s: missing %s control in order: %s", value, kind, page)
				break
			}
			at += next + 1
		}
	}
	for _, source := range []string{
		`{% FormWith(data) do |f| %}{{ f.RadioButton("public", "x") }}{% end %}`, `{% FormWith(data) do |f| %}{{ f.FileField("") }}{% end %}`, `{% FormWith(data) do |f| %}{{ f.FileField("photo") }}{% end %}`, `{% FormWith(data) do |f| %}{{ f.FileField("author") }}{% end %}`,
		`{% FormWith(data) do |f| %}{{ f.TimeField("missing") }}{% end %}`, `{% FormWith(data) do |f| %}{{ f.RadioButtons("missing", data.Categories) }}{% end %}`,
	} {
		builderClient(t, source).Get("/reviews/new", 500)
	}
}

func TestRadioGroup(t *testing.T) {
	t.Parallel()
	client := builderClient(t, `{% FormWith(data) do |f| %}{{ f.RadioButtons("category_id", data.Categories, legend: "Shelf", required: true) }}{{ f.RadioButtons("author", data.Categories, aria: {describedby: "hint"}) }}{% end %}
{% FormTag("/search", method: "get", class: "find") do %}<input name="q">{% end %}{% FormTag("/reviews/1", method: "delete", multipart: true) do %}x{% end %}`)
	page := client.Get("/reviews/new", 200)
	body := page.Body.String()
	for _, want := range []string{`<legend>Shelf</legend>`, `required="required"`, `<form action="/search" method="get"`, `name="_method" type="hidden" value="DELETE"`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s in %s", want, body)
		}
	}
	// The visitor's choice disappeared, and the author is missing.
	body = client.Post("/reviews", url.Values{"authenticity_token": {webtest.Token(t, page)}, "review[author]": {""}, "review[category_id]": {"9"}, "review[body]": {"x"}, "review[rating]": {"1"}, "review[public]": {"0", "1"}}, 422).Body.String()
	for _, want := range []string{`value="9" name="review[category_id]" checked="checked"`, `aria-describedby="hint review-author-error"`, `aria-invalid="true"`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s in %s", want, body)
		}
	}
	for _, source := range []string{`{% FormWith(data) do |f| %}{{ f.RadioButtons("public", data.Categories) }}{% end %}`, `{% FormWith(data) do |f| %}{{ f.RadioButtons("category_id", data.Twice) }}{% end %}`, `{% FormTag("https://other.example/") do %}x{% end %}`, `{% FormTag("/x", method: "trace") do %}x{% end %}`, `{% FormTag("/x", method: "get", multipart: true) do %}x{% end %}`} {
		builderClient(t, source).Get("/reviews/new", 500)
	}
}

func TestFormSave(t *testing.T) {
	t.Parallel()
	author := model.Field[builderReview, string]("author")
	var taken model.Errors[builderReview]
	taken.Add(author, "Already reviewed.")
	failed := errors.New("database is down")
	for name, test := range map[string]struct {
		author  string
		write   error
		saved   bool
		err     error
		message string
	}{
		"saved":           {author: "Ann", saved: true},
		"invalid":         {message: "Name yourself."},
		"rejected write":  {author: "Ann", write: fmt.Errorf("save: %w", taken), message: "Already reviewed."},
		"failed":          {author: "Ann", write: failed, err: failed},
		"failed rollback": {author: "Ann", write: errors.Join(taken, failed), err: failed},
	} {
		r := webtest.Form(t, "POST", "/reviews", url.Values{"review[author]": {test.author}, "review[body]": {"x"}, "review[category_id]": {"1"}, "review[rating]": {"1"}, "review[public]": {"0", "1"}})
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		f, in := builderFields(web.Paths("/reviews").Form(0), builderReview{}, r)
		var errs model.Errors[builderReview]
		errs.Require(author, in.Author, "Name yourself.")
		wrote := false
		saved, err := f.Save(errs, func() error { wrote = true; return test.write })
		field, fieldErr := f.Field("author")
		if saved != test.saved || !errors.Is(err, test.err) || (err == nil) != (test.err == nil) || field.Error != test.message || fieldErr != nil || wrote != (test.author != "") {
			t.Errorf("%s: saved %v, error %v, message %q", name, saved, err, field.Error)
		}
	}
}
