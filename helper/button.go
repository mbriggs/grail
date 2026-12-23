package helper

import (
	"errors"
	"html/template"
	"slices"
	"strings"
)

// ButtonOptions choose a button's method and attributes. FormClass styles the
// form around it.
type ButtonOptions struct {
	Method    string
	FormClass Tokens
	Attrs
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
	button, err := Element("button", body, o.Attrs, "type", "submit")
	if err != nil {
		return "", err
	}
	// Turbo must handle this form even where Drive is off.
	return Element("form", hidden+button, Attrs{Class: o.FormClass}, "action", action, "method", "post", "data-turbo", "true")
}
