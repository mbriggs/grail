package web

import (
	"errors"
	"html/template"
	"reflect"
	"strings"
)

// FormHelpers belongs to one render. Standalone views without a request token
// can submit GET forms. Local writes require FormProtection.
type FormHelpers struct{ Token string }

type Submission struct {
	Action, Method string
	Hidden         template.HTML
	Multipart      bool
}

// WithFiles asks the shared form partial to encode the entire submission
// as multipart/form-data, including when no submit button was clicked.
func (s Submission) WithFiles() (Submission, error) {
	if s.Method != "post" {
		return Submission{}, errors.New("web: a file upload requires a write method")
	}
	s.Multipart = true
	return s, nil
}

func (f FormHelpers) Submission(action, method string) (Submission, error) {
	if !LocalPath(action) {
		return Submission{}, errors.New("web: expected a local form action")
	}
	switch method {
	case "GET":
		return Submission{Action: action, Method: "get"}, nil
	case "POST", "PUT", "PATCH", "DELETE":
	default:
		return Submission{}, errors.New("web: unsupported form method")
	}
	if f.Token == "" {
		return Submission{}, errors.New("web: missing form token")
	}
	override := ""
	if method != "POST" {
		override = `<input name="_method" type="hidden" value="` + method + `">`
	}
	hidden := `<input type="hidden" name="authenticity_token" value="` + hiddenValue(f.Token) + `">` + override
	// #nosec G203 -- hiddenValue escapes the token. The method is one of the literals above.
	return Submission{Action: action, Method: "post", Hidden: template.HTML(hidden)}, nil
}

func hiddenValue(value string) string {
	// Match html/template's additional escaping of '+' in attribute values.
	return strings.ReplaceAll(template.HTMLEscapeString(value), "+", "&#43;")
}

var button = template.Must(template.New("button").Parse(`<form action="{{.Action}}" method="{{.Method}}">{{.Hidden}}<button>{{.Label}}</button></form>`))

func (f FormHelpers) ButtonTo(label, action, method string) (template.HTML, error) {
	submit, err := f.Submission(action, method)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	out.Grow(len(submit.Hidden) + len(label) + len(action) + 64)
	if err := button.Execute(&out, struct {
		Label string
		Submission
	}{Submission: submit, Label: label}); err != nil {
		return "", err
	}
	// #nosec G203 -- html/template rendered the entire buffer.
	return template.HTML(out.String()), nil
}

// CSRFToken returns the masked token for the current request.
func (c *Controller) CSRFToken() string { return Token(c.Request) }

// Submission prepares a local form with the current request's token.
func (c *Controller) Submission(action, method string) (Submission, error) {
	return FormHelpers{Token: c.CSRFToken()}.Submission(action, method)
}

// FormFor prepares a POST for a new resource or a PATCH for an existing one.
// Pass a Form, a FormTarget or an editor embedding either.
func (c *Controller) FormFor(form interface{ formTarget() FormTarget }) (Submission, error) {
	v := reflect.ValueOf(form)
	if form == nil || v.Kind() == reflect.Pointer && v.IsNil() {
		return Submission{}, errors.New("web: missing form target")
	}
	target := form.formTarget()
	return c.Submission(target.Action, target.Method())
}

// LoginSubmission prepares a POST form that carries the local destination
// from RedirectToLogin across retries. An invalid destination is replaced
// with the same local fallback used by ReturnTo. Direct visits omit the field.
func (c *Controller) LoginSubmission(action, fallback string) (Submission, error) {
	form, err := c.Submission(action, "POST")
	if err != nil {
		return Submission{}, err
	}
	if path, supplied := c.returnPath(fallback); supplied {
		// #nosec G203 -- hiddenValue escapes the return path for this quoted attribute.
		form.Hidden += template.HTML(`<input type="hidden" name="return_to" value="` + hiddenValue(path) + `">`)
	}
	return form, nil
}

// ButtonTo renders a local one-button form with the current request's token.
func (c *Controller) ButtonTo(label, action, method string) (template.HTML, error) {
	return FormHelpers{Token: c.CSRFToken()}.ButtonTo(label, action, method)
}
