package web

import (
	"cmp"
	"errors"
	"fmt"
	"html/template"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mbriggs/grail/helper"
)

// RequestHelpers are the template helpers that depend on the current request.
// Controller.Helpers combines them with the helpers that need none. Never use
// them for HTML that other visitors receive, since a form carries this
// visitor's token.
type RequestHelpers struct{ controller *Controller }

// PageHelper is every helper Grail supplies to a page.
type PageHelper struct {
	RequestHelpers
	helper.Base
}

// RequestHelpers lets an application combine these with its own helpers.
func (c *Controller) RequestHelpers() RequestHelpers { return RequestHelpers{controller: c} }

// Helpers supplies a template's bare calls such as LinkTo. Declare a method
// with this name on the application controller to add or replace helpers.
func (c *Controller) Helpers() PageHelper { return PageHelper{RequestHelpers: c.RequestHelpers()} }

// ButtonOptions choose a button's method and attributes. FormClass styles the
// form around it.
type ButtonOptions = helper.ButtonOptions

// ButtonTo writes a form with one button. The method defaults to POST.
func (h RequestHelpers) ButtonTo(label helper.Content, action string, options ...ButtonOptions) (template.HTML, error) {
	var o ButtonOptions
	if len(options) > 0 {
		o = options[0]
	}
	text, err := helper.Base{}.SafeJoin([]any{label}, "")
	if err != nil {
		return "", err
	}
	return h.buttonTo(text, action, o)
}

// ButtonToBlock puts the content of a do ... end block inside the button.
func (h RequestHelpers) ButtonToBlock(action string, options ButtonOptions, block helper.Block) (template.HTML, error) {
	body, err := block()
	if err != nil {
		return "", err
	}
	return h.buttonTo(body, action, options)
}

func (h RequestHelpers) buttonTo(body template.HTML, action string, o ButtonOptions) (template.HTML, error) {
	submit, err := h.controller.Submission(action, methodName(o.Method))
	if err != nil {
		return "", err
	}
	control, err := helper.Element("button", body, o.Attrs, "type", "submit")
	if err != nil {
		return "", err
	}
	return helper.Element("form", submit.Hidden+control, helper.Attrs{Class: o.FormClass}, "action", submit.Action, "method", submit.Method)
}

func methodName(method string) string {
	if method == "" {
		return "POST"
	}
	return strings.ToUpper(method)
}

// CSRFMetaTags lets scripts send this visitor's token in X-CSRF-Token.
func (h RequestHelpers) CSRFMetaTags() (template.HTML, error) {
	param, err := helper.Element("meta", "", helper.Attrs{}, "name", "csrf-param", "content", "authenticity_token")
	if err != nil {
		return "", err
	}
	token, err := helper.Element("meta", "", helper.Attrs{}, "name", "csrf-token", "content", h.controller.CSRFToken())
	return param + token, err
}

// CurrentPage reports whether a local path is the page being shown. The query
// counts only when the path includes one.
func (h RequestHelpers) CurrentPage(path string) bool {
	r := h.controller.Request
	if r == nil || r.Method != "GET" && r.Method != "HEAD" {
		return false
	}
	path, _, _ = strings.Cut(path, "#")
	path, query, hasQuery := strings.Cut(path, "?")
	if path == "" || hasQuery && query != r.URL.RawQuery {
		return false
	}
	return strings.TrimSuffix(r.URL.EscapedPath(), "/") == strings.TrimSuffix(path, "/")
}

// LinkToUnlessCurrent shows the label alone on the page it would link to.
func (h RequestHelpers) LinkToUnlessCurrent(label helper.Content, path string, options ...helper.LinkOptions) (template.HTML, error) {
	return helper.Base{}.LinkToIf(!h.CurrentPage(path), label, path, options...)
}

// BoundForm is a Form that RecordForm has filled in.
type BoundForm interface {
	formTarget() FormTarget
	boundSummary() []string
	isNew() bool
	Field(name string) (Field, error)
}

func (f Form[T]) boundSummary() []string { return f.Summary }
func (f Form[T]) isNew() bool            { return f.ID == 0 && f.submitted == nil }

// FormOptions are the attributes of a form. Set multipart to upload files.
type FormOptions struct {
	Multipart bool
	helper.Attrs
}

// FormWithBlock writes a form's action, method and token around its fields.
// A template calls it as FormWith(data.Form) do |f|.
func (h RequestHelpers) FormWithBlock(form BoundForm, options FormOptions, body func(FormBuilder) (template.HTML, error)) (template.HTML, error) {
	submit, err := h.controller.FormFor(form)
	if err != nil {
		return "", err
	}
	fields, err := body(FormBuilder{form: form})
	if err != nil {
		return "", err
	}
	own := []string{"action", submit.Action, "method", submit.Method}
	if options.Multipart {
		own = append(own, "enctype", "multipart/form-data")
	}
	return helper.Element("form", submit.Hidden+fields, options.Attrs, own...)
}

// PlainFormOptions choose a form's method and attributes. The method defaults to
// POST. Use method: "get" for a search.
type PlainFormOptions struct {
	Method    string
	Multipart bool
	helper.Attrs
}

// FormTagBlock writes a form that no record backs, such as a search or a delete
// button with extra fields. It adds the token and method a write needs.
func (h RequestHelpers) FormTagBlock(action string, options PlainFormOptions, block helper.Block) (template.HTML, error) {
	body, err := block()
	if err != nil {
		return "", err
	}
	submit, err := h.controller.Submission(action, methodName(options.Method))
	if err != nil {
		return "", err
	}
	own := []string{"action", submit.Action, "method", submit.Method}
	if options.Multipart {
		if _, err := submit.WithFiles(); err != nil {
			return "", err
		}
		own = append(own, "enctype", "multipart/form-data")
	}
	return helper.Element("form", submit.Hidden+body, options.Attrs, own...)
}

// FormBuilder writes the controls of one bound form. It shows a rejected value
// and its error, and only accepts fields the form declares. A control changes
// how a field looks, never what the server accepts.
type FormBuilder struct{ form BoundForm }

// InputOptions are the attributes of an input or text area.
type InputOptions struct {
	Min, Max, Step helper.Content
	MinLength      *int `option:"minlength"`
	MaxLength      *int `option:"maxlength"`
	Rows, Cols     *int
	Pattern        string
	InputMode      string `option:"inputmode"`
	Accept         string
	Multiple       bool
	helper.Attrs
}

func (o InputOptions) own() ([]string, error) {
	var own []string
	for _, pair := range []struct {
		value helper.Content
		name  string
	}{{o.Min, "min"}, {o.Max, "max"}, {o.Step, "step"}} {
		if text := helper.Text(pair.value); text != "" {
			own = append(own, pair.name, text)
		}
	}
	for _, pair := range []struct {
		value *int
		name  string
	}{{o.MinLength, "minlength"}, {o.MaxLength, "maxlength"}, {o.Rows, "rows"}, {o.Cols, "cols"}} {
		if pair.value != nil {
			own = append(own, pair.name, strconv.Itoa(*pair.value))
		}
	}
	for _, pair := range [][2]string{{"pattern", o.Pattern}, {"inputmode", o.InputMode}, {"accept", o.Accept}} {
		if pair[1] != "" {
			own = append(own, pair[0], pair[1])
		}
	}
	if o.Multiple {
		own = append(own, "multiple", "multiple")
	}
	return own, nil
}

func option[T any](options []T) T {
	var o T
	if len(options) > 0 {
		o = options[0]
	}
	return o
}

// controlAttributes names the control and points assistive technology at its error.
func controlAttributes(field Field, a *helper.Attrs) []string {
	if a.ID == "" {
		a.ID = field.ID
	}
	own := []string{"name", field.Name}
	if field.Error != "" {
		aria := maps.Clone(a.Aria)
		if aria == nil {
			aria = map[string]any{}
		}
		aria["invalid"] = true
		aria["describedby"] = []any{a.Aria["describedby"], field.ID + "-error"}
		a.Aria = aria
	}
	return own
}

func (b FormBuilder) input(name, kind string, options []InputOptions, show bool) (template.HTML, error) {
	field, err := b.form.Field(name)
	if err != nil {
		return "", err
	}
	o := option(options)
	own := append(controlAttributes(field, &o.Attrs), "type", kind)
	if show {
		own = append(own, "value", field.Value)
	}
	extra, err := o.own()
	if err != nil {
		return "", err
	}
	return helper.Element("input", "", o.Attrs, append(own, extra...)...)
}

// TextField writes a single-line text input.
func (b FormBuilder) TextField(name string, options ...InputOptions) (template.HTML, error) {
	return b.input(name, "text", options, true)
}

// EmailField writes an email input.
func (b FormBuilder) EmailField(name string, options ...InputOptions) (template.HTML, error) {
	return b.input(name, "email", options, true)
}

// PasswordField writes a password input. It never repeats a submitted value.
func (b FormBuilder) PasswordField(name string, options ...InputOptions) (template.HTML, error) {
	return b.input(name, "password", options, false)
}

// URLField writes a web address input.
func (b FormBuilder) URLField(name string, options ...InputOptions) (template.HTML, error) {
	return b.input(name, "url", options, true)
}

// TelephoneField writes a phone number input.
func (b FormBuilder) TelephoneField(name string, options ...InputOptions) (template.HTML, error) {
	return b.input(name, "tel", options, true)
}

// SearchField writes a search input.
func (b FormBuilder) SearchField(name string, options ...InputOptions) (template.HTML, error) {
	return b.input(name, "search", options, true)
}

// ColorField writes a color picker.
func (b FormBuilder) ColorField(name string, options ...InputOptions) (template.HTML, error) {
	return b.input(name, "color", options, true)
}

// HiddenField writes a hidden input. A visitor can still change its value.
func (b FormBuilder) HiddenField(name string, options ...InputOptions) (template.HTML, error) {
	return b.input(name, "hidden", options, true)
}

// NumberField writes a number input, or a text input when the browser would
// discard a rejected value.
func (b FormBuilder) NumberField(name string, options ...InputOptions) (template.HTML, error) {
	return b.numeric(name, "number", options)
}

// RangeField writes a slider.
func (b FormBuilder) RangeField(name string, options ...InputOptions) (template.HTML, error) {
	return b.numeric(name, "range", options)
}

func (b FormBuilder) numeric(name, kind string, options []InputOptions) (template.HTML, error) {
	field, err := b.form.Field(name)
	if err != nil {
		return "", err
	}
	if field.Value != "" {
		value, ok := browserNumber(field.Value)
		switch {
		case !ok:
			kind = "text"
		case kind == "range" && !onSlider(value, option(options)):
			kind = "number"
		}
	}
	return b.input(name, kind, options, true)
}

// A browser blanks a number input that holds anything else, such as +1 or NaN.
var browserNumberText = regexp.MustCompile(`^-?([0-9]+(\.[0-9]+)?|\.[0-9]+)([eE][+-]?[0-9]+)?$`)

func browserNumber(text string) (float64, bool) {
	value, err := strconv.ParseFloat(text, 64)
	return value, err == nil && browserNumberText.MatchString(text)
}

// onSlider reports whether a slider can show the value. A browser moves any
// other value to the nearest stop and would submit that instead.
func onSlider(value float64, o InputOptions) bool {
	limit := func(v helper.Content, otherwise float64) float64 {
		if n, ok := browserNumber(helper.Text(v)); ok {
			return n
		}
		return otherwise
	}
	low, high, step := limit(o.Min, 0), limit(o.Max, 100), limit(o.Step, 1)
	if value < low || value > high {
		return false
	}
	if helper.Text(o.Min) == "" || helper.Text(o.Step) == "any" || step <= 0 {
		return true
	}
	stops := (value - low) / step
	return math.Abs(stops-math.Round(stops)) < 1e-9
}

// DateField writes a calendar date input.
func (b FormBuilder) DateField(name string, options ...InputOptions) (template.HTML, error) {
	return b.temporal(name, "date", options)
}

// DatetimeLocalField writes a date and time input. The value is in UTC.
func (b FormBuilder) DatetimeLocalField(name string, options ...InputOptions) (template.HTML, error) {
	return b.temporal(name, "datetime-local", options)
}

// Browsers erase a date they cannot read. Show it as text for correction.
func (b FormBuilder) temporal(name, kind string, options []InputOptions) (template.HTML, error) {
	field, err := b.form.Field(name)
	if err != nil {
		return "", err
	}
	valid := false
	if kind == "date" {
		_, err = time.Parse(time.DateOnly, field.Value)
		valid = err == nil
	} else {
		day, _, _ := strings.Cut(field.Value, "T")
		_, err = time.Parse(time.DateOnly, day)
		valid = err == nil && nativeTimestamp.MatchString(field.Value)
	}
	if field.Value != "" && !valid {
		kind = "text"
	}
	return b.input(name, kind, options, true)
}

// TextArea writes a text area and keeps a leading blank line.
func (b FormBuilder) TextArea(name string, options ...InputOptions) (template.HTML, error) {
	field, err := b.form.Field(name)
	if err != nil {
		return "", err
	}
	o := option(options)
	own := controlAttributes(field, &o.Attrs)
	extra, err := o.own()
	if err != nil {
		return "", err
	}
	text, err := helper.Base{}.SafeJoin([]string{field.Value}, "")
	if err != nil {
		return "", err
	}
	return helper.Element("textarea", "\n"+text, o.Attrs, append(own, extra...)...)
}

// MonthField writes a month control for a text field such as 2026-12.
func (b FormBuilder) MonthField(name string, options ...InputOptions) (template.HTML, error) {
	return b.dated(name, "month", options, func(v string) bool {
		at, err := time.Parse("2006-01", v)
		return err == nil && at.Year() > 0
	})
}

// WeekField writes a week control for a text field such as 2026-W52.
func (b FormBuilder) WeekField(name string, options ...InputOptions) (template.HTML, error) {
	return b.dated(name, "week", options, validWeek)
}

var weekValue = regexp.MustCompile(`^(\d{4})-W(\d{2})$`)

func validWeek(v string) bool {
	parts := weekValue.FindStringSubmatch(v)
	if parts == nil {
		return false
	}
	year, _ := strconv.Atoi(parts[1]) // Both match digits.
	week, _ := strconv.Atoi(parts[2])
	// December 28 always falls in the year's last week.
	_, last := time.Date(year, 12, 28, 0, 0, 0, 0, time.UTC).ISOWeek()
	return year > 0 && week > 0 && week <= last
}

var clockValue = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d(:[0-5]\d(\.\d{1,3})?)?$`)

// TimeField writes a time control for a text field such as 09:30.
func (b FormBuilder) TimeField(name string, options ...InputOptions) (template.HTML, error) {
	return b.dated(name, "time", options, clockValue.MatchString)
}

// dated keeps a value the control would drop in a plain text input.
func (b FormBuilder) dated(name, kind string, options []InputOptions, valid func(string) bool) (template.HTML, error) {
	field, err := b.form.Field(name)
	if err != nil {
		return "", err
	}
	if field.Value != "" && !valid(field.Value) {
		kind = "text"
	}
	return b.input(name, kind, options, true)
}

// FileOptions limit the files a browser offers. Check the upload again when it
// arrives, since a request can contain any file.
type FileOptions struct {
	Accept   string
	Multiple bool
	helper.Attrs
}

// FileField writes a file input. A file is not a bound field, so its name is
// used as written and Label and Error don't know it. Set multipart: true on
// FormWith. Read the file with SingleFile, then ReadUpload.
func (FormBuilder) FileField(name string, options ...FileOptions) (template.HTML, error) {
	o := option(options)
	if name == "" {
		return "", errors.New("web: a file field needs a name")
	}
	own := []string{"type", "file", "name", name}
	if o.ID == "" {
		own = append(own, "id", name)
	}
	if o.Accept != "" {
		own = append(own, "accept", o.Accept)
	}
	if o.Multiple {
		own = append(own, "multiple", "multiple")
	}
	return helper.Element("input", "", o.Attrs, own...)
}

// RadioButton writes one choice of a field, without a label. RadioButtons
// writes the whole group.
func (b FormBuilder) RadioButton(name, value string, options ...helper.TagOptions) (template.HTML, error) {
	field, err := b.radioField(name)
	if err != nil {
		return "", err
	}
	o := option(options)
	if o.ID == "" {
		o.ID = field.ID + "_" + radioID.ReplaceAllString(value, "_")
	}
	return b.radio(field, value, o.Attrs, controlAttributes(field, &o.Attrs))
}

func (b FormBuilder) radioField(name string) (Field, error) {
	field, err := b.form.Field(name)
	if err == nil && field.Kind == "checkbox" {
		err = fmt.Errorf("web: checkbox %q cannot be a radio button", name)
	}
	return field, err
}

func (b FormBuilder) radio(field Field, value string, a helper.Attrs, own []string) (template.HTML, error) {
	own = append([]string{"type", "radio", "value", value}, own...)
	// A new integer field starts at zero, which is no choice at all.
	unset := b.form.isNew() && field.Kind == "integer" && value == "0"
	if field.Value == value && !unset {
		own = append(own, "checked", "checked")
	}
	return helper.Element("input", "", a, own...)
}

var radioID = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

// RadioOptions are the attributes of the group. Legend replaces the label
// declared on the input.
type RadioOptions struct {
	Legend string
	helper.Attrs
}

// RadioButtons writes a labeled button for each choice in a fieldset that names
// the field. It replaces Label for this field. A submitted value that is no longer
// a choice stays visible.
func (b FormBuilder) RadioButtons(name string, choices []Option, options ...RadioOptions) (template.HTML, error) {
	field, err := b.radioField(name)
	if err != nil {
		return "", err
	}
	o := option(options)
	body, err := labeled("legend", cmp.Or(o.Legend, field.Label), "")
	if err != nil {
		return "", err
	}
	known := func(choice Option) bool { return choice.Value == field.Value }
	unset := field.Value == "" || field.Value == "0" && field.Kind == "integer" && b.form.isNew()
	if !unset && !slices.ContainsFunc(choices, known) {
		choices = append(slices.Clone(choices), Option{Value: field.Value, Label: field.Value})
	}
	if o.ID == "" {
		o.ID = field.ID
	}
	required := o.Required // A fieldset cannot be required, but its buttons can.
	o.Required = false
	for i, choice := range choices {
		if slices.ContainsFunc(choices[:i], func(earlier Option) bool { return earlier.Value == choice.Value }) {
			return "", fmt.Errorf("web: duplicate option for %q", name)
		}
		id := o.ID + "_" + strconv.Itoa(i+1)
		button, err := b.radio(field, choice.Value, helper.Attrs{ID: id, Required: required}, []string{"name", field.Name})
		if err != nil {
			return "", err
		}
		label, err := labeled("label", choice.Label, button+" ", "for", id)
		if err != nil {
			return "", err
		}
		body += label
	}
	controlAttributes(field, &o.Attrs) // The error describes the group.
	return helper.Element("fieldset", body, o.Attrs, "role", "radiogroup")
}

func labeled(tag, text string, before template.HTML, own ...string) (template.HTML, error) {
	escaped, err := helper.Base{}.SafeJoin([]string{text}, "")
	if err != nil {
		return "", err
	}
	return helper.Element(tag, before+escaped, helper.Attrs{}, own...)
}

// CheckBox writes a check box and the hidden value that means no.
func (b FormBuilder) CheckBox(name string, options ...helper.TagOptions) (template.HTML, error) {
	field, err := b.form.Field(name)
	if err != nil {
		return "", err
	}
	if field.Kind != "checkbox" {
		return "", fmt.Errorf("web: %q is not a true or false field", name)
	}
	o := option(options)
	// The hidden value alone would turn a disabled, checked box off.
	hidden, err := helper.Element("input", "", helper.Attrs{Disabled: o.Disabled}, "type", "hidden", "name", field.Name, "value", "0", "autocomplete", "off")
	if err != nil {
		return "", err
	}
	own := append(controlAttributes(field, &o.Attrs), "type", "checkbox", "value", "1")
	if field.Checked {
		own = append(own, "checked", "checked")
	}
	box, err := helper.Element("input", "", o.Attrs, own...)
	return hidden + box, err
}

// SelectOptions describe a list. Prompt appears until a choice is made.
// IncludeBlank always offers an empty choice.
type SelectOptions struct {
	Prompt       string
	IncludeBlank bool
	helper.Attrs
}

// Select writes a list of choices. A rejected or missing choice stays visible.
// Check the choice again when saving, since a request can send any value.
func (b FormBuilder) Select(name string, choices []Option, options ...SelectOptions) (template.HTML, error) {
	field, err := b.form.Field(name)
	if err != nil {
		return "", err
	}
	if field.Kind == "checkbox" {
		return "", fmt.Errorf("web: checkbox %q cannot be a select", name)
	}
	o := option(options)
	own := controlAttributes(field, &o.Attrs)
	list, selected := selectChoices(field, choices, o, b.form.isNew())
	var body template.HTML
	marked := false
	for _, choice := range list {
		text, err := helper.Base{}.SafeJoin([]string{choice.Label}, "")
		if err != nil {
			return "", err
		}
		attributes := []string{"value", choice.Value}
		if choice.Value == selected && !marked {
			marked = true
			attributes = append(attributes, "selected", "selected")
		}
		item, err := helper.Element("option", text, helper.Attrs{}, attributes...)
		if err != nil {
			return "", err
		}
		body += item
	}
	return helper.Element("select", body, o.Attrs, own...)
}

// selectChoices adds a prompt, a blank or the submitted value to the choices,
// so the browser never appears to pick one the visitor did not.
func selectChoices(field Field, choices []Option, o SelectOptions, isNew bool) (list []Option, selected string) {
	known := slices.ContainsFunc(choices, func(choice Option) bool { return choice.Value == field.Value })
	selected = field.Value
	// A new integer field starts at zero, which is no choice at all.
	if isNew && selected == "0" && field.Kind == "integer" && !known {
		selected = ""
	}
	switch {
	case o.Prompt != "" && selected == "":
		list = append(list, Option{Label: o.Prompt})
	case o.IncludeBlank || selected == "" && !known:
		list = append(list, Option{})
	}
	if selected != "" && !known {
		list = append(list, Option{Value: selected, Label: selected})
	}
	return append(list, choices...), selected
}

// LabelOptions can replace the text declared on the input. Set for: when the
// control has its own id:.
type LabelOptions struct {
	Text, For string
	helper.Attrs
}

// Label writes a field's label.
func (b FormBuilder) Label(name string, options ...LabelOptions) (template.HTML, error) {
	field, err := b.form.Field(name)
	if err != nil {
		return "", err
	}
	o := option(options)
	if o.Text == "" {
		o.Text = field.Label
	}
	text, err := helper.Base{}.SafeJoin([]string{o.Text}, "")
	if err != nil {
		return "", err
	}
	return helper.Element("label", text, o.Attrs, "for", cmp.Or(o.For, field.ID))
}

// Error writes a field's message, or nothing when it is valid.
func (b FormBuilder) Error(name string, options ...helper.TagOptions) (template.HTML, error) {
	field, err := b.form.Field(name)
	if err != nil || field.Error == "" {
		return "", err
	}
	o := option(options)
	if o.Class == nil {
		o.Class = "error"
	}
	text, err := helper.Base{}.SafeJoin([]string{field.Error}, "")
	if err != nil {
		return "", err
	}
	return helper.Element("p", text, o.Attrs, "id", field.ID+"-error", "role", "alert")
}

// Errors lists the messages that belong to no single field.
func (b FormBuilder) Errors(options ...helper.TagOptions) (template.HTML, error) {
	messages := b.form.boundSummary()
	if len(messages) == 0 {
		return "", nil
	}
	o := option(options)
	if o.Class == nil {
		o.Class = "error"
	}
	var body template.HTML
	for _, message := range messages {
		item, err := helper.Base{}.ContentTag("li", message)
		if err != nil {
			return "", err
		}
		body += item
	}
	return helper.Element("ul", body, o.Attrs, "role", "alert")
}

// Submit writes the form's button.
func (b FormBuilder) Submit(label string, options ...helper.TagOptions) (template.HTML, error) {
	if label == "" {
		return "", errors.New("web: a submit button needs a label")
	}
	text, err := helper.Base{}.SafeJoin([]string{label}, "")
	if err != nil {
		return "", err
	}
	return helper.Element("button", text, option(options).Attrs, "type", "submit")
}
