package web

import (
	"errors"
	"html/template"
	"strings"
)

// FormHelpers belongs to one render. Standalone views without a request token
// can submit GET forms. Local writes require FormProtection.
type FormHelpers struct{ Token string }

type Submission struct {
	Action, Method string
	Hidden         template.HTML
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
	// Only the token varies in this fixed, quoted attribute. Match
	// html/template's additional escaping of '+' in attribute values.
	token := strings.ReplaceAll(template.HTMLEscapeString(f.Token), "+", "&#43;")
	override := ""
	if method != "POST" {
		override = `<input name="_method" type="hidden" value="` + method + `">`
	}
	hidden := `<input type="hidden" name="authenticity_token" value="` + token + `">` + override
	return Submission{Action: action, Method: "post", Hidden: template.HTML(hidden)}, nil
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
		Submission
		Label string
	}{submit, label}); err != nil {
		return "", err
	}
	return template.HTML(out.String()), nil
}

// Forms supplies local form helpers with the current request's token.
func (c *Controller) Forms() FormHelpers { return FormHelpers{Token: Token(c.Request)} }
