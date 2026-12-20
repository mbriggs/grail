package web

import (
	"html/template"
	"strings"
)

const errorAttributes = `aria-invalid="true" aria-describedby="{{.ID}}-error"`
const endInput = ` {{if .Error}}` + errorAttributes + `{{end}}>`
const inputControl = `<input id="{{.ID}}" name="{{.Name}}" value="{{.Value}}" `

func inputTemplate(attributes string) *template.Template {
	return template.Must(template.New("input").Parse(inputControl + attributes + endInput))
}

var textControl = inputTemplate("")
var controls = map[string]*template.Template{
	"decimal": inputTemplate(`inputmode="decimal"`),
	"integer": inputTemplate(`inputmode="numeric"`),
	"date":    inputTemplate(`type="date"`),
	"email":   inputTemplate(`type="email"`),
	"checkbox": template.Must(template.New("checkbox").Parse(
		`<input type="hidden" name="{{.Name}}" value="0" autocomplete="off">` +
			inputControl + `type="checkbox"{{if .Checked}} checked{{end}}` + endInput)),
	// HTML drops the first newline after the textarea start tag.
	"textarea": template.Must(template.New("textarea").Parse(
		`<textarea id="{{.ID}}" name="{{.Name}}"{{if .Error}} ` + errorAttributes + "{{end}}>\n{{.Value}}</textarea>")),
}

// Control renders the default input or textarea, including a checkbox's
// hidden fallback. Pair it with a label for ID and put any error at ID+"-error".
func (f Field) Control() (template.HTML, error) {
	t := controls[f.Kind]
	if t == nil {
		t = textControl
	}
	var out strings.Builder
	out.Grow(len(f.Value) + 128)
	if err := t.Execute(&out, f); err != nil {
		return "", err
	}
	return template.HTML(out.String()), nil
}
