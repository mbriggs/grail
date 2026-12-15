package dispatch

import (
	"errors"
	"html/template"
	"strings"

	"grail/web"
)

// Forms belongs to one render. Standalone views without a request token
// can submit GET forms. Local writes require FormProtection.
type Forms struct{ Token string }

type Submission struct {
	Action, Method string
	Hidden         template.HTML
}

func (f Forms) Submission(action, method string) (Submission, error) {
	if !web.LocalPath(action) {
		return Submission{}, errors.New("dispatch: expected a local form action")
	}
	switch method {
	case "GET":
		return Submission{Action: action, Method: "get"}, nil
	case "POST", "PUT", "PATCH", "DELETE":
	default:
		return Submission{}, errors.New("dispatch: unsupported form method")
	}
	if f.Token == "" {
		return Submission{}, errors.New("dispatch: missing form token")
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

func (f Forms) ButtonTo(label, action, method string) (template.HTML, error) {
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
