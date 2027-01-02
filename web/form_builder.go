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
	"github.com/mbriggs/grail/model"
)

// RequestHelpers are the template helpers that depend on the current request.
// Controller.Helpers combines them with the helpers that need none. Never use
// them for HTML that other visitors receive, since a form carries this
// visitor's token.
type RequestHelpers struct {
	controller *Controller
	renderer   ControlRenderer
}

// WithRenderer writes every form control on the page through one function, such
// as to give inputs an application's classes. See ControlRenderer.
func (h RequestHelpers) WithRenderer(renderer ControlRenderer) RequestHelpers {
	h.renderer = renderer
	return h
}

func (h RequestHelpers) builder(form formFields, renderer ControlRenderer) FormBuilder {
	if renderer == nil {
		renderer = h.renderer
	}
	return FormBuilder{form: form, renderer: renderer, rows: map[string]fieldRow{}, identity: new(template.HTML)}
}

// PageHelper is every helper Grail supplies to a page.
type PageHelper struct {
	RequestHelpers
	helper.Base
}

// ImageTag also accepts the name of a file in web/assets.
func (h PageHelper) ImageTag(name string, options ...ImageOptions) (template.HTML, error) {
	return h.RequestHelpers.ImageTag(name, options...)
}

// RequestHelpers lets an application combine these with its own helpers.
func (c *Controller) RequestHelpers() RequestHelpers { return RequestHelpers{controller: c} }

// Helpers supplies a template's bare calls such as LinkTo. Declare a method
// with this name on the application controller to add or replace helpers.
func (c *Controller) Helpers() PageHelper { return PageHelper{RequestHelpers: c.RequestHelpers()} }

// ButtonOptions choose a button's method, extra values and attributes.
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
	return helper.ButtonForm(body, submit.Hidden, o, "action", submit.Action, "method", submit.Method)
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
	formFields
	formTarget() FormTarget
	names() []string
	hasFile() bool
}

// formFields is what a builder needs from a Form, a ChildRecord or a plain form.
type formFields interface {
	boundSummary() []string
	Field(name string) (Field, error)
}

func (f Form[T]) names() []string {
	names := make([]string, len(f.Fields))
	for i, field := range f.Fields {
		names[i] = field.column
	}
	return names
}

func (f Form[T]) boundSummary() []string { return f.Summary }
func (f Form[T]) isNew() bool            { return f.ID == 0 && f.submitted == nil }

// FormOptions are the attributes of a form. Set multipart to upload files.
// A form with a Form.File is multipart already. Renderer replaces the page's
// ControlRenderer for this form.
type FormOptions struct {
	Multipart bool
	Renderer  ControlRenderer
	helper.Attrs
}

// FormWithBlock writes a form's action, method and token around its fields.
// A template calls it as FormWith(data.Form) do |f|.
func (h RequestHelpers) FormWithBlock(form BoundForm, options FormOptions, body func(FormBuilder) (template.HTML, error)) (template.HTML, error) {
	submit, err := h.controller.FormFor(form)
	if err != nil {
		return "", err
	}
	fields, err := body(h.builder(form, options.Renderer))
	if err != nil {
		return "", err
	}
	own := []string{"action", submit.Action, "method", submit.Method}
	if options.Multipart || form.hasFile() {
		own = append(own, "enctype", "multipart/form-data")
	}
	return helper.Element("form", submit.Hidden+fields, options.Attrs, own...)
}

// FieldsForBlock writes the controls of another form inside this one, such as a
// row of a nested collection. It adds no form element. Form is a Form or a ChildRecord.
// Pass the ChildRecord to include the hidden ID that says which record the row is.
func (h RequestHelpers) FieldsForBlock(form formFields, options FieldsOptions, body func(FormBuilder) (template.HTML, error)) (template.HTML, error) {
	if options.Scope != "" {
		return "", errors.New("web: scope: cannot rename the fields of a form")
	}
	b := h.builder(form, options.Renderer)
	var identity template.HTML
	if row, ok := form.(interface{ identity() (name, id string) }); ok {
		if name, id := row.identity(); id != "" {
			hidden, err := helper.Element("input", "", helper.Attrs{}, "type", "hidden", "name", name, "value", id)
			if err != nil {
				return "", err
			}
			identity = hidden
		}
	}
	// It goes beside the first control, since a block around a <tr> can't start with one.
	*b.identity = identity
	fields, err := body(b)
	if err != nil {
		return "", err
	}
	if !strings.Contains(string(fields), string(identity)) {
		fields = identity + fields // The block wrote no control, or dropped the first one.
	}
	return fields, nil
}

// FieldsBlock writes controls that no record backs and adds no form element. Use it
// in a partial that a form surrounds, or for controls that a script reads. A
// template calls it as Fields(scope: "user") do |f|.
func (h RequestHelpers) FieldsBlock(options FieldsOptions, body func(FormBuilder) (template.HTML, error)) (template.HTML, error) {
	return body(h.builder(plainForm{scope: options.Scope}, options.Renderer))
}

// FieldsOptions choose how a group of controls is named and written.
type FieldsOptions struct {
	Scope    string
	Renderer ControlRenderer
}

// PlainFormOptions choose a form's method and attributes. The method defaults to
// POST. Use method: "get" for a search. Scope: "user" names a field user[email].
// ReturnTo carries the page that RedirectToLogin came from, or is itself the
// destination if that is missing or unsafe.
type PlainFormOptions struct {
	Method, Scope, ReturnTo string
	Multipart               bool
	Renderer                ControlRenderer
	helper.Attrs
}

// FormTagBlock writes a form that no record backs, such as a search or a sign-in.
// It adds the token and method a write needs. A template calls it as FormTag(path)
// do |f|. The builder accepts any field name, and value: fills it in.
func (h RequestHelpers) FormTagBlock(action string, options PlainFormOptions, body func(FormBuilder) (template.HTML, error)) (template.HTML, error) {
	fields, err := body(h.builder(plainForm{scope: options.Scope}, options.Renderer))
	if err != nil {
		return "", err
	}
	submit, err := h.plainSubmission(action, options)
	if err != nil {
		return "", err
	}
	own := []string{"action", submit.Action, "method", submit.Method}
	if submit.Multipart {
		own = append(own, "enctype", "multipart/form-data")
	}
	return helper.Element("form", submit.Hidden+fields, options.Attrs, own...)
}

func (h RequestHelpers) plainSubmission(action string, options PlainFormOptions) (submit Submission, err error) {
	if options.ReturnTo == "" {
		submit, err = h.controller.Submission(action, methodName(options.Method))
	} else if methodName(options.Method) == "POST" {
		submit, err = h.controller.LoginSubmission(action, options.ReturnTo)
	} else {
		err = errors.New("web: return_to: needs a POST form")
	}
	if err == nil && options.Multipart {
		return submit.WithFiles()
	}
	return submit, err
}

// HiddenFieldTag writes a hidden value under exactly this name, such as a version
// that a bound form does not declare. A visitor can still change it.
func (RequestHelpers) HiddenFieldTag(name string, value helper.Content, options ...helper.TagOptions) (template.HTML, error) {
	if name == "" {
		return "", errors.New("web: a hidden field needs a name")
	}
	return helper.Element("input", "", option(options).Attrs, "type", "hidden", "name", name, "value", helper.Text(value))
}

// plainForm names controls that no record backs.
type plainForm struct{ scope string }

func (plainForm) boundSummary() []string { return nil }

var controlID = regexp.MustCompile(`[^a-zA-Z0-9_]+`)

// Field puts the scope before any brackets, so ids[] becomes user[ids][].
func (f plainForm) Field(name string) (Field, error) {
	key, rest, nested := strings.Cut(name, "[")
	if key == "" {
		return Field{}, errors.New("web: a control needs a name")
	}
	if nested {
		rest = "[" + rest
	}
	full := name
	if f.scope != "" {
		full = f.scope + "[" + key + "]" + rest
	}
	label := strings.TrimSpace(strings.ReplaceAll(strings.TrimSuffix(key, "_id"), "_", " "))
	if label != "" {
		label = strings.ToUpper(label[:1]) + label[1:]
	}
	return Field{Name: full, ID: strings.Trim(controlID.ReplaceAllString(full, "-"), "-"), Label: label}, nil
}

// FormBuilder writes the controls of one bound form. It shows a rejected value
// and its error, and only accepts fields the form declares. A control changes
// how a field looks, never what the server accepts.
type FormBuilder struct {
	form     formFields
	renderer ControlRenderer
	rows     map[string]fieldRow // The rows being written, by field.
	identity *template.HTML      // The hidden ID that the first control brings along.
}

// WithRenderer returns a builder for the same form that writes through another function,
// so that a component can draw one control its own way. It passes every part to that
// function, so call only the control on it. With nil it writes as Grail does by default.
//
//	return f.WithRenderer(func(c web.Control) (template.HTML, error) { return toggle(c, o) }).CheckBox(name)
func (b FormBuilder) WithRenderer(renderer ControlRenderer) FormBuilder {
	b.renderer = renderer
	return b
}

type fieldRow struct {
	hint template.HTML
	id   string
}

// FieldOptions fill in a FormTag field. FormWith supplies its own value, which may be
// one that was just rejected, so it refuses this one.
type FieldOptions struct{ Value helper.Content }

// Field returns a field's name, ID, label, value, error and choices, for a control
// of your own. Inside a row it has the row's hint too. Pass a component's value: on
// as FieldOptions, so that it works on a FormTag form only. The form still decides
// which fields exist, so an unknown name fails.
//
//	{% f.Row("size", hint: "Pick one") do %}{{ Combobox(f.Field("size")) }}{% end %}
func (b FormBuilder) Field(name string, options ...FieldOptions) (Field, error) {
	return b.field(name, option(options).Value)
}

// field finds a control and fills in a plain form's value. A bound form already
// has one, which may be a rejected value that value: would hide.
func (b FormBuilder) field(name string, value helper.Content) (Field, error) {
	field, err := b.form.Field(name)
	if err != nil {
		return Field{}, err
	}
	field.Hint, field.row = b.rows[name].hint, b.rows[name].id
	if value == nil {
		return field, nil
	}
	if _, plain := b.form.(plainForm); !plain {
		return Field{}, fmt.Errorf("web: value: cannot replace what the form holds for %q", name)
	}
	field.Value = helper.Text(value)
	return field, nil
}

// InputOptions are the attributes of an input or text area. Value fills in a
// FormTag control. FormWith supplies its own.
type InputOptions struct {
	Value          helper.Content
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

// controlAttributes names the control and points assistive technology at its hint
// and error.
func controlAttributes(field Field, a *helper.Attrs) []string {
	*a = field.Attrs(*a)
	return []string{"name", field.Name}
}

func (b FormBuilder) input(name, kind string, options []InputOptions, show bool) (template.HTML, error) {
	o := option(options)
	field, err := b.field(name, o.Value)
	if err != nil {
		return "", err
	}
	own := append(controlAttributes(field, &o.Attrs), "type", kind)
	if show {
		own = append(own, "value", field.Value)
	}
	extra, err := o.own()
	if err != nil {
		return "", err
	}
	return b.write(Control{Kind: kind, Field: field, Attrs: o.Attrs, element: "input", own: append(own, extra...)})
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
// It has no ID unless you set one, since a page often repeats the form around it.
// Nobody sees it, so a ControlRenderer does not receive it. A true or false field needs
// CheckBox, which sends two values.
func (b FormBuilder) HiddenField(name string, options ...InputOptions) (template.HTML, error) {
	o := option(options)
	field, err := b.field(name, o.Value)
	if err != nil {
		return "", err
	}
	if field.Kind == "checkbox" {
		return "", fmt.Errorf("web: %q is true or false, so it needs CheckBox. For a hidden 0 or 1, make it a string", name)
	}
	hidden, err := helper.Element("input", "", o.Attrs, "type", "hidden", "name", field.Name, "value", field.Value)
	return b.identified(hidden), err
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
	field, err := b.field(name, option(options).Value)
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

// DatetimeLocalField writes a date and time input for the field's value as it is.
func (b FormBuilder) DatetimeLocalField(name string, options ...InputOptions) (template.HTML, error) {
	return b.temporal(name, "datetime-local", options)
}

// Browsers erase a date they cannot read. Show it as text for correction.
func (b FormBuilder) temporal(name, kind string, options []InputOptions) (template.HTML, error) {
	field, err := b.field(name, option(options).Value)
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
		valid = err == nil && nativeTimestamp.MatchString(field.Value) && field.parseCode != repeatedTime
	}
	if field.Value != "" && !valid {
		kind = "text"
	}
	return b.input(name, kind, options, true)
}

// TextArea writes a text area and keeps a leading blank line.
func (b FormBuilder) TextArea(name string, options ...InputOptions) (template.HTML, error) {
	o := option(options)
	field, err := b.field(name, o.Value)
	if err != nil {
		return "", err
	}
	own := controlAttributes(field, &o.Attrs)
	extra, err := o.own()
	if err != nil {
		return "", err
	}
	text, err := helper.Base{}.SafeJoin([]string{field.Value}, "")
	if err != nil {
		return "", err
	}
	return b.write(Control{Kind: "textarea", Field: field, Attrs: o.Attrs, Body: "\n" + text, element: "textarea", own: append(own, extra...)})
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
	field, err := b.field(name, option(options).Value)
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

// FileField writes a file input. Set multipart: true on the form. Read the file
// with SingleFile, then ReadUpload. On a FormWith form, declare the file with
// Form.File, which limits its size and shows what is wrong with it.
func (b FormBuilder) FileField(name string, options ...FileOptions) (template.HTML, error) {
	field, err := b.Field(name)
	if err != nil {
		return "", fmt.Errorf("%w. Declare a file with Form.File", err)
	}
	o := option(options)
	if _, plain := b.form.(plainForm); !plain && (field.Kind != "file" || o.Multiple) {
		return "", fmt.Errorf("web: %q is not a file field that takes this. Form.File declares one file", name)
	}
	own := append([]string{"type", "file"}, controlAttributes(field, &o.Attrs)...)
	if o.Accept != "" {
		own = append(own, "accept", o.Accept)
	}
	if o.Multiple {
		own = append(own, "multiple", "multiple")
	}
	return b.write(Control{Kind: "file", Field: field, Attrs: o.Attrs, element: "input", own: own})
}

func (b FormBuilder) fileControl(name string, o InputOptions) (template.HTML, error) {
	if _, err := b.field(name, o.Value); err != nil {
		return "", err
	}
	return b.FileField(name, FileOptions{Accept: o.Accept, Multiple: o.Multiple, Attrs: o.Attrs})
}

// Control writes a field with the control that suits its type, such as a date
// picker, a check box or the choices given to Form.Select.
func (b FormBuilder) Control(name string, options ...InputOptions) (template.HTML, error) {
	field, err := b.Field(name)
	if err != nil {
		return "", err
	}
	o := option(options)
	switch {
	case len(field.options) > 0:
		return b.Select(name, field.options, SelectOptions{Value: o.Value, Attrs: o.Attrs})
	case field.Kind == "checkbox":
		return b.CheckBox(name, ChoiceOptions{Value: o.Value, Attrs: o.Attrs})
	case field.Kind == "file":
		return b.fileControl(name, o)
	case field.Kind == "textarea":
		return b.TextArea(name, o)
	case field.Kind == "email":
		return b.EmailField(name, o)
	case field.Kind == "date":
		return b.DateField(name, o)
	case field.Kind == "timestamp":
		if field.needsText() {
			return b.TextField(name, o)
		}
		if helper.Text(o.Step) == "" {
			o.Step = "any"
		}
		return b.DatetimeLocalField(name, o)
	case field.Kind == "integer":
		o.InputMode = cmp.Or(o.InputMode, "numeric")
	case field.Kind == "decimal":
		o.InputMode = cmp.Or(o.InputMode, "decimal")
	case field.Kind == "uuid":
		o.Pattern = cmp.Or(o.Pattern, model.UUIDPattern)
		o.Placeholder = cmp.Or(o.Placeholder, "00000000-0000-0000-0000-000000000000")
		if _, set := o.Other["spellcheck"]; !set {
			other := map[string]any{"spellcheck": "false"}
			maps.Copy(other, o.Other)
			o.Other = other
		}
	}
	return b.TextField(name, o)
}

// RowOptions are the attributes of a row's control. Hint is help shown under it.
// Text is the label, if the field's own name for it doesn't fit.
type RowOptions struct {
	Hint helper.Content
	Text string
	InputOptions
}

// RowBlockOptions are the attributes of a row's label. Hint is help shown under
// the control.
type RowBlockOptions struct {
	Hint helper.Content
	LabelOptions
}

// Row writes a field's label, control, hint and error in a div with the class
// field. A ControlRenderer receives each part, then the row.
func (b FormBuilder) Row(name string, options ...RowOptions) (template.HTML, error) {
	o := option(options)
	return b.row(name, o.Value, RowBlockOptions{Hint: o.Hint, LabelOptions: LabelOptions{Text: o.Text, For: o.ID}}, func() (template.HTML, error) {
		return b.Control(name, o.InputOptions)
	})
}

// RowBlock writes the same row around a control of your choice, such as an email
// field on a form with no record. Its options belong to the label. A template
// calls it as f.Row("email") do. The hint describes the field's controls inside.
func (b FormBuilder) RowBlock(name string, options RowBlockOptions, control helper.Block) (template.HTML, error) {
	return b.row(name, nil, options, control)
}

func (b FormBuilder) row(name string, value helper.Content, options RowBlockOptions, control helper.Block) (out template.HTML, err error) {
	hint, err := helper.Base{}.SafeJoin([]any{options.Hint}, "")
	if err != nil {
		return "", err
	}
	if helper.Blank(hint) {
		hint = "" // Not the hint of a row around this one.
	}
	defer func(outer fieldRow) { b.rows[name] = outer }(b.rows[name])
	b.rows[name] = fieldRow{hint, options.For}
	field, err := b.field(name, value)
	if err != nil {
		return "", err
	}
	var parts RowParts
	if parts.Label, err = b.Label(name, options.LabelOptions); err != nil {
		return "", err
	}
	if parts.Control, err = control(); err != nil {
		return "", err
	}
	if parts.Hint, err = b.hint(field); err != nil {
		return "", err
	}
	if parts.Error, err = b.Error(name); err != nil {
		return "", err
	}
	body := parts.Label + parts.Control + parts.Hint + parts.Error
	return b.write(Control{Kind: "row", Field: field, Attrs: helper.Attrs{Class: "field"}, Body: body, Parts: parts, element: "div"})
}

func (b FormBuilder) hint(field Field) (template.HTML, error) {
	if field.Hint == "" {
		return "", nil
	}
	return b.write(Control{Kind: "hint", Field: field, Attrs: helper.Attrs{Class: "hint"}, Body: field.Hint, element: "p", own: []string{"id", field.part("hint")}})
}

// Rows writes the form's general errors and a row for every field it declares.
func (b FormBuilder) Rows() (template.HTML, error) {
	form, ok := b.form.(interface{ names() []string })
	if !ok {
		return "", errors.New("web: only a FormWith form declares its fields. Write each one of a FormTag form")
	}
	body, err := b.Errors()
	if err != nil {
		return "", err
	}
	for _, name := range form.names() {
		row, err := b.Row(name)
		if err != nil {
			return "", err
		}
		body += row
	}
	return body, nil
}

// ChoiceOptions are the attributes of a check box or radio button. Checked and
// Value belong to FormTag, since FormWith knows its own fields. A check box with a
// Value, such as one of several ids[], sends nothing when it is clear.
type ChoiceOptions struct {
	Checked bool
	Value   helper.Content
	helper.Attrs
}

// RadioButton writes one choice of a field, without a label. RadioButtons
// writes the whole group.
func (b FormBuilder) RadioButton(name string, choice helper.Content, options ...ChoiceOptions) (template.HTML, error) {
	o, value := option(options), helper.Text(choice)
	if o.Value != nil {
		return "", errors.New("web: a radio button's value is its second argument")
	}
	field, err := b.radioField(name)
	if err == nil && o.Checked {
		field, err = b.field(name, value)
	}
	if err != nil {
		return "", err
	}
	if o.ID == "" {
		o.ID = field.ID + "_" + radioID.ReplaceAllString(value, "_")
	}
	return b.radio(field, value, o.Attrs, controlAttributes(field, &o.Attrs))
}

func (b FormBuilder) radioField(name string) (Field, error) {
	field, err := b.Field(name)
	if err == nil && (field.Kind == "checkbox" || field.Kind == "file") {
		err = fmt.Errorf("web: %s %q cannot be a radio button", field.Kind, name)
	}
	return field, err
}

func (b FormBuilder) radio(field Field, value string, a helper.Attrs, own []string) (template.HTML, error) {
	own = append([]string{"type", "radio", "value", value}, own...)
	if field.Value == value && !field.unset {
		own = append(own, "checked", "checked")
	}
	return b.write(Control{Kind: "radio", Field: field, Attrs: a, element: "input", own: own})
}

var radioID = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

// RadioOptions are the attributes of the group. Legend replaces the label
// declared on the input. Value picks a FormTag choice.
type RadioOptions struct {
	Legend string
	Value  helper.Content
	helper.Attrs
}

// RadioButtons writes a labeled button for each choice in a fieldset that names
// the field. It replaces Label for this field. A submitted value that is no longer
// a choice stays visible.
func (b FormBuilder) RadioButtons(name string, choices []Option, options ...RadioOptions) (template.HTML, error) {
	o := option(options)
	field, err := b.radioField(name)
	if err == nil && o.Value != nil {
		field, err = b.field(name, o.Value)
	}
	if err != nil {
		return "", err
	}
	body, err := helper.Base{}.ContentTag("legend", cmp.Or(o.Legend, field.Label))
	if err != nil {
		return "", err
	}
	known := func(choice Option) bool { return choice.Value == field.Value }
	if !field.Unset() && !slices.ContainsFunc(choices, known) {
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
		text, err := helper.Base{}.SafeJoin([]string{choice.Label}, "")
		if err != nil {
			return "", err
		}
		label, err := b.write(Control{Kind: "label", Field: field, Body: button + " " + text, element: "label", own: []string{"for", id}})
		if err != nil {
			return "", err
		}
		body += label
	}
	controlAttributes(field, &o.Attrs) // The error describes the group.
	return b.write(Control{Kind: "radio_group", Field: field, Choices: choices, Attrs: o.Attrs, Body: body, element: "fieldset", own: []string{"role", "radiogroup"}})
}

// CheckBox writes a check box and the hidden value that means no.
func (b FormBuilder) CheckBox(name string, options ...ChoiceOptions) (template.HTML, error) {
	o := option(options)
	value := helper.Text(o.Value)
	field, err := b.Field(name)
	if err != nil {
		return "", err
	}
	_, plain := b.form.(plainForm)
	switch {
	case plain:
		field.Checked = o.Checked
	case o.Checked || value != "":
		return "", fmt.Errorf("web: checked: and value: cannot replace what the form holds for %q", name)
	case field.Kind != "checkbox":
		return "", fmt.Errorf("web: %q is not a true or false field", name)
	}
	field.Value = cmp.Or(value, "1")
	if value != "" && o.ID == "" {
		o.ID = field.ID + "_" + radioID.ReplaceAllString(value, "_")
	}
	own := append(controlAttributes(field, &o.Attrs), "type", "checkbox", "value", field.Value)
	if field.Checked {
		own = append(own, "checked", "checked")
	}
	return b.write(Control{Kind: "checkbox", Field: field, Attrs: o.Attrs, element: "input", own: own, clear: value == ""})
}

// SelectOptions describe a list. Prompt appears until a choice is made.
// IncludeBlank always offers an empty choice. Value picks a FormTag choice.
type SelectOptions struct {
	Value        helper.Content
	Prompt       string
	IncludeBlank bool
	helper.Attrs
}

// Select writes a list of choices. A rejected or missing choice stays visible.
// Check the choice again when saving, since a request can send any value.
func (b FormBuilder) Select(name string, choices []Option, options ...SelectOptions) (template.HTML, error) {
	o := option(options)
	field, err := b.field(name, o.Value)
	if err != nil {
		return "", err
	}
	if field.Kind == "checkbox" || field.Kind == "file" {
		return "", fmt.Errorf("web: %s %q cannot be a select", field.Kind, name)
	}
	own := controlAttributes(field, &o.Attrs)
	list, selected := selectChoices(field, choices, o)
	added := field.addedBlank && slices.Equal(choices, field.options) || len(list) > len(choices) && list[0].Value == ""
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
	field.Value = selected
	return b.write(Control{Kind: "select", Field: field, Choices: list, AddedBlank: added, Attrs: o.Attrs, Body: body, element: "select", own: own})
}

// selectChoices adds a prompt, a blank or the submitted value to the choices,
// so the browser never appears to pick one the visitor did not.
func selectChoices(field Field, choices []Option, o SelectOptions) (list []Option, selected string) {
	known := slices.ContainsFunc(choices, func(choice Option) bool { return choice.Value == field.Value })
	selected = field.Value
	if field.Unset() && !known {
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
	field, err := b.Field(name)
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
	return b.write(Control{Kind: "label", Field: field, Attrs: o.Attrs, Body: text, element: "label", own: []string{"for", cmp.Or(o.For, field.ID)}})
}

// Error writes a field's message, or nothing when it is valid.
func (b FormBuilder) Error(name string, options ...helper.TagOptions) (template.HTML, error) {
	field, err := b.Field(name)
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
	return b.write(Control{Kind: "error", Field: field, Attrs: o.Attrs, Body: text, element: "p", own: []string{"id", field.part("error"), "role", "alert"}})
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
	return b.write(Control{Kind: "errors", Attrs: o.Attrs, Body: body, element: "ul", own: []string{"role", "alert"}})
}

// SubmitOptions are the attributes of a button that sends the form. Name and
// Value tell the server which button it was.
type SubmitOptions struct {
	Name  string
	Value helper.Content
	helper.Attrs
}

// Submit writes the form's button.
func (b FormBuilder) Submit(label string, options ...SubmitOptions) (template.HTML, error) {
	if label == "" {
		return "", errors.New("web: a submit button needs a label")
	}
	text, err := helper.Base{}.SafeJoin([]string{label}, "")
	if err != nil {
		return "", err
	}
	return b.submit(text, option(options))
}

// SubmitBlock puts the content of a do ... end block inside the button, such as an
// icon and a label for screen readers.
func (b FormBuilder) SubmitBlock(options SubmitOptions, block helper.Block) (template.HTML, error) {
	body, err := block()
	if err != nil {
		return "", err
	}
	return b.submit(body, options)
}

func (b FormBuilder) submit(body template.HTML, o SubmitOptions) (template.HTML, error) {
	own := []string{"type", "submit"}
	if o.Name != "" {
		own = append(own, "name", o.Name, "value", helper.Text(o.Value))
	}
	return b.write(Control{Kind: "submit", Attrs: o.Attrs, Body: body, element: "button", own: own})
}
