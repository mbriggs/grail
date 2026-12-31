package webtest

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Submit opens a page, fills in one of its forms and sends it as a browser would,
// with the token, hidden fields, untouched values and first button of the form. It names
// the page as the Referer, unless the page or form asks browsers not to.
// Action is where the form goes. If several go there, put the method first, as in
// "DELETE /items/3". A PATCH, PUT or DELETE form counts as that method.
//
// Changes holds the values to type or choose, by control name. The test fails if the
// form has no such control or doesn't offer that choice. An empty list clears a
// control or its check boxes. A check box keeps its hidden "0", so "1" checks it and
// "0" clears it. To press another button, give its name and value.
//
// It checks no required, pattern or other rule that a browser would, runs no script
// and sends no file. Use Post to send something the page can't, and Multipart for
// an upload.
func (s *Session) Submit(page, action string, changes url.Values, status int) *httptest.ResponseRecorder {
	s.t.Helper()
	base, err := s.origin.Parse(page)
	if err != nil {
		s.t.Fatalf("webtest: page %q: %v", page, err)
	}
	opened := s.Get(page, 200)
	return s.sendForm(opened, findForm(s.t, document(s.t, opened), base, action, changes), changes, status)
}

// SubmitFrom is Submit for a page that the test already has. Use it to answer a
// challenge that the page holds, correct a rejected form or send one form twice.
func (s *Session) SubmitFrom(page *httptest.ResponseRecorder, action string, changes url.Values, status int) *httptest.ResponseRecorder {
	s.t.Helper()
	return s.sendForm(page, findForm(s.t, document(s.t, page), s.address(page), action, changes), changes, status)
}

// Press opens a page and presses the button with this label, as a visitor reads it.
// It then sends the button's form by the rules of Submit. Use it when several forms go
// to one address. The label is the button's aria-label, or else its text or value.
//
// The test fails if no enabled button has the label, or if several do, such as one
// Delete button for each row. Use Submit for those, since each has its own address.
func (s *Session) Press(page, label string, changes url.Values, status int) *httptest.ResponseRecorder {
	s.t.Helper()
	opened := s.Get(page, 200)
	return s.sendForm(opened, findButton(s.t, document(s.t, opened), s.address(opened), label, changes), changes, status)
}

// FormValues returns what SubmitFrom would send, without its files. Change them to
// send what the page doesn't allow, then use Post.
func (s *Session) FormValues(page *httptest.ResponseRecorder, action string, changes url.Values) url.Values {
	s.t.Helper()
	values, _ := findForm(s.t, document(s.t, page), s.address(page), action, changes).values(s.t, changes)
	return values
}

// address is where a page came from, for a form whose action is relative or missing.
func (s *Session) address(page *httptest.ResponseRecorder) *url.URL {
	if at, ok := s.pages.Load(page); ok {
		return at.(*url.URL)
	}
	return s.origin.JoinPath("/") // Another session opened it.
}

// referer is what a browser would send from a page to its own site. The session doesn't
// know the address of a page that another one opened.
func (s *Session) referer(page *httptest.ResponseRecorder) string {
	at, ok := s.pages.Load(page)
	if !ok {
		return ""
	}
	address := *at.(*url.URL)
	address.User, address.Fragment, address.RawFragment = nil, "", ""
	named := page.Result().Header.Values("Referrer-Policy")
	for n := range document(s.t, page).Descendants() {
		if n.DataAtom == atom.Meta && strings.EqualFold(attribute(n, "name"), "referrer") && !inTemplate(n) {
			named = append(named, attribute(n, "content"))
		}
	}
	policy := ""
	for name := range strings.SplitSeq(strings.Join(named, ","), ",") {
		if name = strings.ToLower(strings.TrimSpace(name)); slices.Contains(referrerPolicies, name) {
			policy = name // The last one that a browser knows counts.
		}
	}
	full := address.String()
	switch {
	case policy == "no-referrer":
		return ""
	case policy == "origin" || policy == "strict-origin" || len(full) > 4096: // A browser's limit.
		return s.origin.Scheme + "://" + s.origin.Host + "/"
	}
	return full
}

var referrerPolicies = []string{"no-referrer", "no-referrer-when-downgrade", "same-origin", "origin", "strict-origin",
	"origin-when-cross-origin", "strict-origin-when-cross-origin", "unsafe-url"}

func (s *Session) sendForm(page *httptest.ResponseRecorder, form pageForm, changes url.Values, status int) *httptest.ResponseRecorder {
	s.t.Helper()
	target := form.target
	if target.Scheme != s.origin.Scheme || target.Host != s.origin.Host {
		s.t.Fatalf("webtest: the form leaves this site for %s", target)
	}
	values, files := form.values(s.t, changes)
	target = &url.URL{Path: target.Path, RawPath: target.RawPath, RawQuery: target.RawQuery}
	var r *http.Request
	switch {
	case !form.post:
		target.RawQuery = values.Encode()
		r = httptest.NewRequestWithContext(s.t.Context(), http.MethodGet, target.String(), nil)
	case form.multipart:
		r = Multipart(s.t, target.String(), values, files...)
	default:
		for _, file := range files {
			values.Add(file.Field, "") // Without multipart a browser sends only the name.
		}
		r = Form(s.t, http.MethodPost, target.String(), values)
	}
	if from := s.referer(page); from != "" && !form.noReferrer {
		r.Header.Set("Referer", from)
	}
	return s.Do(r, status)
}

// pageForm is a form together with the button that sends it.
type pageForm struct {
	target          *url.URL
	button          *html.Node // Nil if the form has none.
	method          string
	controls        []*html.Node
	post, multipart bool
	noReferrer      bool
}

func findForm(t testing.TB, doc *html.Node, page *url.URL, action string, changes url.Values) pageForm {
	t.Helper()
	method, path, named := strings.Cut(action, " ")
	if !named {
		method, path = "", action
	}
	want, err := page.Parse(path)
	if err != nil {
		t.Fatalf("webtest: action %q: %v", action, err)
	}
	var found []pageForm
	var others []string
	for n := range doc.Descendants() {
		if n.DataAtom != atom.Form || inTemplate(n) {
			continue
		}
		match := false
		for _, form := range submissions(t, doc, n, page) {
			others = append(others, form.method+" "+form.target.RequestURI())
			if match || form.target.String() != want.String() || method != "" && method != form.method || !form.presses(changes) {
				continue
			}
			match = true
			found = append(found, form)
		}
	}
	if len(found) == 0 {
		t.Fatalf("webtest: no form or button for %q. The page has %q", action, slices.Compact(others))
	} else if len(found) > 1 {
		t.Fatalf("webtest: %d forms go to %q. Put the method first, as in \"DELETE /items/3\", or use Post", len(found), action)
	}
	return found[0]
}

func findButton(t testing.TB, doc *html.Node, page *url.URL, label string, changes url.Values) pageForm {
	t.Helper()
	var found []pageForm
	var others []string
	for n := range doc.Descendants() {
		if n.DataAtom != atom.Form || inTemplate(n) {
			continue
		}
		for _, form := range submissions(t, doc, n, page) {
			if form.button == nil {
				continue
			}
			others = append(others, buttonLabel(form.button))
			if buttonLabel(form.button) == label {
				found = append(found, form)
			}
		}
	}
	if len(found) == 0 {
		t.Fatalf("webtest: no enabled button says %q. The page has %q", label, others)
	} else if len(found) > 1 {
		t.Fatalf("webtest: %d buttons say %q. Use Submit with the address of the form", len(found), label)
	}
	if !found[0].presses(changes) {
		t.Fatalf("webtest: the changes press another button than %q", label)
	}
	return found[0]
}

func buttonLabel(n *html.Node) string {
	label := attribute(n, "aria-label")
	if label == "" {
		switch {
		case n.DataAtom == atom.Button:
			label = visibleText(n)
		case isImage(n):
			label = attribute(n, "alt")
		case !hasAttribute(n, "value"):
			label = "Submit" // What a browser shows.
		default:
			label = attribute(n, "value")
		}
	}
	return strings.Join(strings.Fields(label), " ")
}

// submissions lists each way to send a form: one for every button, in order, then
// one without a button for a form that a script sends.
func submissions(t testing.TB, doc, form *html.Node, page *url.URL) []pageForm {
	t.Helper()
	controls := ownedControls(doc, form)
	var buttons []*html.Node
	for _, n := range controls {
		if isSubmit(n) {
			buttons = append(buttons, n)
		}
	}
	var out []pageForm
	for _, button := range append(buttons, nil) {
		setting := func(name string) string {
			if button != nil && hasAttribute(button, "form"+name) {
				return attribute(button, "form"+name)
			}
			return attribute(form, name)
		}
		if strings.EqualFold(setting("method"), "dialog") {
			continue // It closes a dialog and sends nothing.
		}
		// An empty action means this page, including its query.
		target, err := page.Parse(setting("action"))
		if err != nil {
			t.Fatalf("webtest: form action: %v", err)
		}
		target.Fragment, target.RawFragment = "", ""
		f := pageForm{target: target, button: button, controls: controls, method: "GET",
			noReferrer: slices.Contains(strings.Fields(strings.ToLower(attribute(form, "rel"))), "noreferrer")}
		if strings.EqualFold(setting("method"), "post") {
			f.post, f.method = true, overriddenMethod(controls)
			f.multipart = strings.EqualFold(setting("enctype"), "multipart/form-data")
		}
		out = append(out, f)
	}
	return out
}

func overriddenMethod(controls []*html.Node) string {
	for _, n := range controls {
		if name, kind, _ := controlAttributes(n); name == "_method" && kind == "hidden" && controlValue(n) != "" {
			return strings.ToUpper(controlValue(n))
		}
	}
	return "POST"
}

// presses reports whether this submission uses the button that changes ask for, or
// that they ask for none.
func (f pageForm) presses(changes url.Values) bool {
	for _, n := range f.controls {
		name := attribute(n, "name")
		if want, named := changes[name]; named && isSubmit(n) && !f.hasField(name) {
			return f.button != nil && attribute(f.button, "name") == name && slices.Equal(want, []string{controlValue(f.button)})
		}
	}
	return true
}

func (f pageForm) hasField(name string) bool {
	return slices.ContainsFunc(f.controls, func(n *html.Node) bool { return attribute(n, "name") == name && isField(n) })
}

// ownedControls lists the enabled controls that a form sends, in page order. The
// form attribute can move one in from elsewhere on the page, or out.
func ownedControls(doc, form *html.Node) []*html.Node {
	var controls []*html.Node
	for n := range doc.Descendants() {
		control := n.DataAtom == atom.Input || n.DataAtom == atom.Select || n.DataAtom == atom.Textarea || n.DataAtom == atom.Button
		if control && formOwner(doc, n) == form && !disabledControl(n) {
			controls = append(controls, n)
		}
	}
	return controls
}

func formOwner(doc, n *html.Node) *html.Node {
	if inTemplate(n) {
		return nil
	}
	if hasAttribute(n, "form") {
		id := attribute(n, "form")
		for other := range doc.Descendants() {
			if id != "" && other.Type == html.ElementNode && attribute(other, "id") == id && !inTemplate(other) {
				if other.DataAtom == atom.Form {
					return other
				}
				return nil
			}
		}
		return nil
	}
	for parent := range n.Ancestors() {
		if parent.DataAtom == atom.Form {
			return parent
		}
	}
	return nil
}

// disabledControl also covers a control in a data list, or in a disabled fieldset
// outside its first legend.
func disabledControl(n *html.Node) bool {
	if hasAttribute(n, "disabled") {
		return true
	}
	child := n
	for parent := range n.Ancestors() {
		if parent.DataAtom == atom.Datalist || parent.DataAtom == atom.Fieldset && hasAttribute(parent, "disabled") && child != firstLegend(parent) {
			return true
		}
		child = parent
	}
	return false
}

func firstLegend(fieldset *html.Node) *html.Node {
	for n := range fieldset.ChildNodes() {
		if n.DataAtom == atom.Legend {
			return n
		}
	}
	return nil
}

func attribute(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func isSubmit(n *html.Node) bool {
	kind := strings.ToLower(attribute(n, "type"))
	if n.DataAtom == atom.Button {
		return kind != "button" && kind != "reset"
	}
	return n.DataAtom == atom.Input && (kind == "submit" || kind == "image")
}

// isField reports a control that holds a value, which leaves out every button.
func isField(n *html.Node) bool {
	if n.DataAtom == atom.Button {
		return false
	}
	_, kind, _ := controlAttributes(n)
	return n.DataAtom != atom.Input || !slices.Contains([]string{"submit", "image", "button", "reset"}, kind)
}

// values collects what the form sends, with the changes made.
func (f pageForm) values(t testing.TB, changes url.Values) (url.Values, []File) {
	t.Helper()
	values := url.Values{}
	groups, files := f.fields(t, changes)
	for name, controls := range groups {
		if want, changed := changes[name]; changed {
			values[name] = fill(t, name, controls, want)
			continue
		}
		for i, n := range controls {
			if !slices.ContainsFunc(controls[i+1:], func(later *html.Node) bool { return isRadio(n) && isRadio(later) && hasAttribute(later, "checked") }) {
				values[name] = append(values[name], shownValues(n)...)
			}
		}
	}
	pressed := ""
	if f.button != nil {
		if pressed = attribute(f.button, "name"); pressed != "" && !isImage(f.button) {
			values.Add(pressed, controlValue(f.button))
		}
	}
	for name := range changes {
		if groups[name] == nil && name != pressed {
			t.Fatalf("webtest: the form to %s has no enabled control named %q", f.target.RequestURI(), name)
		}
	}
	return browserLines(values), files
}

// browserLines ends each line as a browser does when it sends a text area, and
// drops names that nothing was chosen for.
func browserLines(values url.Values) url.Values {
	out := url.Values{}
	for name, sent := range values {
		for _, value := range sent {
			out.Add(name, strings.NewReplacer("\r\n", "\r\n", "\r", "\r\n", "\n", "\r\n").Replace(value))
		}
	}
	return out
}

// fields groups the controls that hold a value by name, and lists the file inputs.
func (f pageForm) fields(t testing.TB, changes url.Values) (groups map[string][]*html.Node, files []File) {
	t.Helper()
	groups = map[string][]*html.Node{}
	for _, n := range f.controls {
		name, kind, _ := controlAttributes(n)
		switch {
		case name == "" || !isField(n):
		case kind == "file" && n.DataAtom == atom.Input:
			if _, changed := changes[name]; changed {
				t.Fatalf("webtest: %q is a file. Send it with Multipart", name)
			}
			files = append(files, File{Field: name})
		default:
			groups[name] = append(groups[name], n)
		}
	}
	return groups, files
}

// isImage reports a picture that sends the form. A browser adds where it was
// clicked, which a test has no use for.
func isImage(n *html.Node) bool {
	return n.DataAtom == atom.Input && strings.EqualFold(attribute(n, "type"), "image")
}

func isRadio(n *html.Node) bool {
	return n.DataAtom == atom.Input && strings.EqualFold(attribute(n, "type"), "radio")
}

// isListBox reports a list that shows several lines, which can start with no choice.
func isListBox(n *html.Node) bool {
	size, err := strconv.Atoi(attribute(n, "size"))
	return err == nil && size > 1
}

func isChoice(n *html.Node) bool {
	_, kind, _ := controlAttributes(n)
	return n.DataAtom == atom.Input && (kind == "checkbox" || kind == "radio")
}

// choiceValue is what a check box or radio button sends. One without a value says on.
func choiceValue(n *html.Node) string {
	if !hasAttribute(n, "value") {
		return "on"
	}
	return attribute(n, "value")
}

// shownValues lists what an untouched control sends.
func shownValues(n *html.Node) []string {
	switch {
	case isChoice(n):
		if !hasAttribute(n, "checked") {
			return nil
		}
		return []string{choiceValue(n)}
	case n.DataAtom == atom.Select && hasAttribute(n, "multiple"):
		var values []string
		for option := range n.Descendants() {
			if option.DataAtom == atom.Option && hasAttribute(option, "selected") && !disabledOption(option) {
				values = append(values, controlValue(option))
			}
		}
		return values
	case n.DataAtom == atom.Select:
		if option := selectedOption(n); option == nil || disabledOption(option) || isListBox(n) && !hasAttribute(option, "selected") {
			return nil // A disabled prompt sends nothing.
		}
	}
	return []string{controlValue(n)}
}

// fill gives the controls of one name new values, in page order. Hidden inputs
// beside a visible control, such as a check box's "0", keep theirs.
func fill(t testing.TB, name string, controls []*html.Node, want []string) []string {
	t.Helper()
	hidden := func(n *html.Node) bool { _, kind, _ := controlAttributes(n); return kind == "hidden" }
	fixed := slices.ContainsFunc(controls, func(n *html.Node) bool { return !hidden(n) })
	left, typed, picked := slices.Clone(want), 0, false
	var sent, kept []string
	for _, n := range controls {
		var values []string
		switch {
		case fixed && hidden(n):
			values = []string{controlValue(n)}
			kept = append(kept, values...)
		case isRadio(n) && picked:
		case isChoice(n):
			values, left = take(left, []string{choiceValue(n)}, 1)
			picked = picked || isRadio(n) && len(values) == 1
		case n.DataAtom == atom.Select:
			values, left = chooseOptions(t, name, n, left)
		case len(left) > 0:
			values, left = left[:1], left[1:]
			typed++
		default:
			if typed > 0 {
				t.Fatalf("webtest: the form has more controls named %q than values %q", name, want)
			}
			values = []string{""}
		}
		sent = append(sent, values...)
	}
	_, left = take(left, kept, len(kept))
	if len(left) != 0 {
		t.Fatalf("webtest: %q doesn't offer %q", name, left)
	}
	return sent
}

func chooseOptions(t testing.TB, name string, n *html.Node, want []string) (chosen, left []string) {
	t.Helper()
	var offered []string
	for option := range n.Descendants() {
		if option.DataAtom == atom.Option && !disabledOption(option) {
			offered = append(offered, controlValue(option))
		}
	}
	if hasAttribute(n, "multiple") {
		return take(want, offered, len(offered))
	}
	if i := slices.IndexFunc(want, func(value string) bool { return slices.Contains(offered, value) }); i >= 0 {
		return want[i : i+1], slices.Concat(want[:i], want[i+1:])
	}
	if !isListBox(n) || len(want) != 0 {
		t.Fatalf("webtest: the list %q needs one of %q, got %q", name, offered, want)
	}
	return nil, nil
}

// take moves up to limit wanted values out of want, in the order they are offered.
func take(want, offered []string, limit int) (taken, left []string) {
	left = slices.Clone(want)
	for _, value := range offered {
		if i := slices.Index(left, value); i >= 0 && len(taken) < limit {
			taken, left = append(taken, value), slices.Delete(left, i, i+1)
		}
	}
	return taken, left
}
