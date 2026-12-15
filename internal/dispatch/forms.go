package dispatch

import (
	"errors"
	"html/template"
	"strings"
)

// Forms belongs to one render. Standalone views without a request token
// can submit GET forms. Local writes require FormProtection.
type Forms struct{ Token string }

type Submission struct {
	Action, Method  string
	Token, Override string
}

func (f Forms) Submission(action, method string) (Submission, error) {
	if !LocalPath(action) {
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
	s := Submission{Action: action, Method: "post", Token: f.Token}
	if method != "POST" {
		s.Override = method
	}
	return s, nil
}

var formTemplates = template.Must(template.New("button").Parse(`<form action="{{.Action}}" method="{{.Method}}">{{template "hidden" .Submission}}<button>{{.Label}}</button></form>
{{- define "hidden"}}{{if .Token}}<input type="hidden" name="authenticity_token" value="{{.Token}}">{{end}}{{if .Override}}<input name="_method" type="hidden" value="{{.Override}}">{{end}}{{end}}`))

func (s Submission) Hidden() (template.HTML, error) {
	return renderForm("hidden", s)
}

func (f Forms) ButtonTo(label, action, method string) (template.HTML, error) {
	submit, err := f.Submission(action, method)
	if err != nil {
		return "", err
	}
	return renderForm("button", struct {
		Submission
		Label string
	}{submit, label})
}

func renderForm(name string, data any) (template.HTML, error) {
	var out strings.Builder
	if err := formTemplates.ExecuteTemplate(&out, name, data); err != nil {
		return "", err
	}
	return template.HTML(out.String()), nil
}
