package helper

import (
	"errors"
	"fmt"
	"html/template"
	"net/url"
	"slices"
	"strings"
)

// ButtonOptions choose a button's method and attributes. Code that decides a whole
// button can return one of these for a template to pass on.
type ButtonOptions struct {
	Method string
	// Params are sent with the button, as hidden fields. Nil sends nothing, and a list
	// repeats its name. A visitor can still change them.
	Params map[string]any
	// Content is HTML from another helper to put before the label, such as an icon.
	Content template.HTML
	// Form holds the attributes of the form around the button. FormClass is short for
	// its class.
	Form      Attrs
	FormClass Tokens
	Attrs
}

// ButtonForm writes a button and the form around it, for a helper in Go. Hidden holds
// the form's own fields. Body and hidden must be escaped HTML, and the caller checks the
// action.
func ButtonForm(body, hidden template.HTML, o ButtonOptions, own ...string) (template.HTML, error) {
	values := url.Values{}
	for name, v := range o.Params {
		if name == "" || slices.Contains(formControls, name) {
			return "", fmt.Errorf("helper: a button can't send %q in params", name)
		}
		list, err := fieldValues(name, v)
		if err != nil {
			return "", err
		}
		values[name] = list
	}
	fields, err := hiddenFields(values, Attrs{})
	if err != nil {
		return "", err
	}
	button, err := Element("button", o.Content+body, o.Attrs, "type", "submit")
	if err != nil {
		return "", err
	}
	return Element("form", hidden+fields+button, o.Form.WithDefaults(Attrs{Class: o.FormClass}), own...)
}

// TurboButtonTo writes a form with one button for HTML that many visitors
// receive, such as a row in a live update. It holds no form token. Turbo sends
// the reader's own token from the page's CSRFMetaTags, so the button works only
// where both are present. Elsewhere use ButtonTo from web.RequestHelpers.
func (Base) TurboButtonTo(label Content, action string, options ...ButtonOptions) (template.HTML, error) {
	body, err := content(label)
	if err != nil {
		return "", err
	}
	return sharedButton(trusted(body), action, first(options))
}

// TurboButtonToBlock puts the content of a do ... end block inside the button.
func (Base) TurboButtonToBlock(action string, options ButtonOptions, block Block) (template.HTML, error) {
	body, err := block()
	if err != nil {
		return "", err
	}
	return sharedButton(body, action, options)
}

func sharedButton(body template.HTML, action string, o ButtonOptions) (template.HTML, error) {
	if !localURL(action) {
		return "", errors.New("helper: a button submits to a path in this application")
	}
	method := strings.ToUpper(o.Method)
	if method != "" && !slices.Contains([]string{"POST", "PUT", "PATCH", "DELETE"}, method) {
		return "", errors.New("helper: a button that changes data needs post, put, patch or delete")
	}
	hidden := template.HTML("")
	if method != "" && method != "POST" {
		override, err := Element("input", "", Attrs{}, "type", "hidden", "name", "_method", "value", method)
		if err != nil {
			return "", err
		}
		hidden = override
	}
	// Turbo must handle this form even where Drive is off.
	return ButtonForm(body, hidden, o, "action", action, "method", "post", "data-turbo", "true")
}
