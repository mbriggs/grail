package webtest

import (
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/model"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// ExampleValues fills the visible scalar controls of a scaffolded form. A select
// that starts blank gets its first real choice.
// Use a unique scope on the page. Set application-specific values such
// as foreign keys on the returned map before posting it. Supply the
// authenticity token, lock version and method override separately.
func ExampleValues(t testing.TB, w *httptest.ResponseRecorder, scope string) url.Values {
	t.Helper()
	values := url.Values{}
	for n := range document(t, w).Descendants() {
		if !formControl(n) {
			continue
		}
		name, kind, mode := controlAttributes(n)
		if !strings.HasPrefix(name, scope+"[") || kind == "hidden" || kind == "file" {
			continue
		}
		if values.Has(name) {
			t.Fatalf("webtest: duplicate example field %q", name)
		}
		if n.DataAtom == atom.Select {
			values.Set(name, exampleOption(n))
		} else {
			setExampleValue(t, values, name, kind, mode)
		}
	}
	if len(values) == 0 {
		t.Fatalf("webtest: no example fields for %q", scope)
	}
	return values
}

// exampleOption keeps the selected choice, or picks the first real one when a
// blank choice is selected.
func exampleOption(n *html.Node) string {
	value := controlValue(n)
	for option := range n.Descendants() {
		if value != "" {
			break
		}
		if option.DataAtom == atom.Option && !disabledOption(option) {
			value = controlValue(option)
		}
	}
	return value
}

// AssertValue checks the exact HTML value of one named scalar input,
// single select or textarea in a form. It decodes entities and preserves whitespace.
// Use a browser to check formatting or changes made by scripts.
func AssertValue(t testing.TB, w *httptest.ResponseRecorder, name, want string) {
	t.Helper()
	var match *html.Node
	for n := range document(t, w).Descendants() {
		if !formControl(n) {
			continue
		}
		field, kind, _ := controlAttributes(n)
		if field == "" || field != name {
			continue
		}
		switch kind {
		case "button", "checkbox", "file", "hidden", "image", "radio", "reset", "submit":
			continue
		}
		if match != nil {
			t.Fatalf("webtest: multiple form controls named %q", name)
			return
		}
		match = n
	}
	if match == nil {
		t.Fatalf("webtest: no scalar form control named %q", name)
	} else if got := controlValue(match); got != want {
		t.Fatalf("webtest: form control %q is %q, want %q", name, got, want)
	}
}

// AssertValues checks that a form page still shows every submitted value.
// It reads the values named scope[...] and fails if one has no visible control.
// A checkbox is checked when its last submitted value isn't 0. It compares the
// chosen radio button and ignores buttons and file inputs. Use it on the
// edit page after saving a record to find a field that the save dropped.
func AssertValues(t testing.TB, w *httptest.ResponseRecorder, scope string, values url.Values) {
	t.Helper()
	shown := map[string]bool{}
	for n := range document(t, w).Descendants() {
		if !formControl(n) {
			continue
		}
		name, kind, _ := controlAttributes(n)
		if !strings.HasPrefix(name, scope+"[") {
			continue
		}
		if !showsValue(n, kind) {
			continue
		}
		shown[name] = true
		// The page can offer a choice the submission didn't make.
		if sent := values[name]; len(sent) != 0 {
			compareControl(t, n, name, kind, sent[len(sent)-1])
		}
	}
	compared := false
	for name, sent := range values {
		if !strings.HasPrefix(name, scope+"[") || len(sent) == 0 {
			continue
		}
		compared = true
		if !shown[name] {
			t.Errorf("webtest: the page shows no value for %q", name)
		}
	}
	if !compared {
		t.Errorf("webtest: no submitted values for %q", scope)
	}
}

func showsValue(n *html.Node, kind string) bool {
	switch kind {
	case "button", "file", "hidden", "image", "reset", "submit":
		return false
	case "radio":
		return hasAttribute(n, "checked")
	}
	return true
}

func compareControl(t testing.TB, n *html.Node, name, kind, sent string) {
	t.Helper()
	if kind == "checkbox" {
		if checked := hasAttribute(n, "checked"); checked != (sent != "0") {
			t.Errorf("webtest: saved %q as %q but the page shows checked as %t", name, sent, checked)
		}
	} else if got := controlValue(n); got != sent {
		t.Errorf("webtest: saved %q as %q but the page shows %q", name, sent, got)
	}
}

// AssertControlValue checks the HTML value of the one input, single select or
// textarea with this name, including hidden and disabled controls and those
// outside a form. Use it for a lock version or the unsaved values on a conflict
// page. It ignores template content. Check a checkbox with AssertChecked.
func AssertControlValue(t testing.TB, w *httptest.ResponseRecorder, name, want string) {
	t.Helper()
	controls := namedControls(document(t, w), name)
	if len(controls) != 1 {
		t.Fatalf("webtest: expected one control named %q, found %d", name, len(controls))
		return
	}
	_, kind, _ := controlAttributes(controls[0])
	if hasAttribute(controls[0], "multiple") {
		kind = "multiple"
	}
	switch kind {
	case "button", "checkbox", "file", "image", "multiple", "radio", "reset", "submit":
		t.Fatalf("webtest: control %q (%s) has no single value", name, kind)
		return
	}
	if got := controlValue(controls[0]); got != want {
		t.Fatalf("webtest: control %q is %q, want %q", name, got, want)
	}
}

// AssertChecked checks whether the one checkbox with this name is checked.
// It ignores the hidden input that supplies the unchecked value, and finds
// disabled checkboxes and those outside a form.
func AssertChecked(t testing.TB, w *httptest.ResponseRecorder, name string, want bool) {
	t.Helper()
	var boxes []*html.Node
	for _, n := range namedControls(document(t, w), name) {
		if _, kind, _ := controlAttributes(n); kind == "checkbox" {
			boxes = append(boxes, n)
		}
	}
	if len(boxes) != 1 {
		t.Fatalf("webtest: expected one checkbox named %q, found %d", name, len(boxes))
		return
	}
	if checked := hasAttribute(boxes[0], "checked"); checked != want {
		t.Fatalf("webtest: checkbox %q checked is %t, want %t", name, checked, want)
	}
}

func hasAttribute(n *html.Node, key string) bool {
	return slices.ContainsFunc(n.Attr, func(a html.Attribute) bool { return a.Key == key })
}

func namedControls(doc *html.Node, name string) []*html.Node {
	var controls []*html.Node
	for n := range doc.Descendants() {
		if n.DataAtom != atom.Input && n.DataAtom != atom.Select && n.DataAtom != atom.Textarea {
			continue
		}
		if field, _, _ := controlAttributes(n); field == name && !inTemplate(n) {
			controls = append(controls, n)
		}
	}
	return controls
}

// Attributes returns every value of an attribute in a page, in the order of its elements, such
// as "data-reorder-id". It leaves out what is inside a template element.
func Attributes(t testing.TB, w *httptest.ResponseRecorder, name string) []string {
	t.Helper()
	name = strings.ToLower(name) // As the parser has them.
	var values []string
	for n := range document(t, w).Descendants() {
		for _, a := range n.Attr {
			if a.Key == name && !inTemplate(n) {
				values = append(values, a.Val)
			}
		}
	}
	return values
}

func inTemplate(n *html.Node) bool {
	for parent := range n.Ancestors() {
		if parent.DataAtom == atom.Template {
			return true
		}
	}
	return false
}

func formControl(n *html.Node) bool {
	if n.Type != html.ElementNode {
		return false
	}
	if n.DataAtom == atom.Select {
		for _, a := range n.Attr {
			if a.Key == "multiple" {
				return false
			}
		}
		return formInput(n)
	}
	return (n.DataAtom == atom.Input || n.DataAtom == atom.Textarea) && formInput(n)
}

// A single select defaults to its first enabled option. The last explicit selection wins.
func selectedOption(n *html.Node) *html.Node {
	var chosen *html.Node
	for option := range n.Descendants() {
		if option.DataAtom != atom.Option {
			continue
		}
		if chosen == nil && !disabledOption(option) {
			chosen = option
		}
		for _, a := range option.Attr {
			if a.Key == "selected" {
				chosen = option
			}
		}
	}
	return chosen
}

func disabledOption(option *html.Node) bool {
	for _, attr := range option.Attr {
		if attr.Key == "disabled" {
			return true
		}
	}
	return option.Parent.DataAtom == atom.Optgroup && disabledOption(option.Parent)
}

func controlValue(n *html.Node) string {
	if n.DataAtom == atom.Select {
		n = selectedOption(n)
		if n == nil {
			return ""
		}
	}
	if n.DataAtom == atom.Textarea {
		if n.FirstChild == nil {
			return ""
		}
		return n.FirstChild.Data
	}
	for _, a := range n.Attr {
		if a.Key == "value" {
			return a.Val
		}
	}
	if n.DataAtom == atom.Option && n.FirstChild != nil {
		return strings.Join(strings.Fields(n.FirstChild.Data), " ")
	}
	return ""
}

func controlAttributes(n *html.Node) (name, kind, mode string) {
	var uuid bool
	for _, a := range n.Attr {
		switch a.Key {
		case "name":
			name = a.Val
		case "type":
			kind = strings.ToLower(a.Val)
		case "pattern":
			uuid = a.Val == model.UUIDPattern
		case "inputmode":
			mode = a.Val
		}
	}
	if uuid && (kind == "" || kind == "text") {
		kind = "uuid"
	}
	return name, kind, mode
}
func setExampleValue(t testing.TB, values url.Values, name, kind, mode string) {
	t.Helper()
	switch kind {
	case "checkbox":
		values[name] = []string{"0", "1"}
	case "date":
		values.Set(name, "2024-02-29")
	case "datetime-local":
		values.Set(name, "2024-02-29T12:34:56.123")
	case "uuid":
		values.Set(name, "3e412227-03b6-486e-9474-e30ceec68ed9")
	case "email":
		values.Set(name, "shop@example.org")
	case "number":
		values.Set(name, "7")
	case "", "text":
		switch mode {
		case "numeric":
			values.Set(name, "7")
		case "decimal":
			values.Set(name, "7.5")
		default:
			values.Set(name, "Example")
		}
	default:
		t.Fatalf("webtest: supply your own values for %q (%s)", name, kind)
	}
}
