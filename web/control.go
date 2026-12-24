package web

import (
	"html/template"
	"regexp"
	"strings"

	"github.com/mbriggs/grail/model"
)

const errorAttributes = `aria-invalid="true" aria-describedby="{{.ID}}-error"`
const endInput = ` {{if .Error}}` + errorAttributes + `{{end}}>`
const inputControl = `<input id="{{.ID}}" name="{{.Name}}" value="{{.Value}}" `

func inputTemplate(attributes string) *template.Template {
	return template.Must(template.New("input").Parse(inputControl + attributes + endInput))
}

var textControl = inputTemplate("")
var nativeTimestamp = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}(:[0-9]{2}(\.[0-9]{1,3})?)?$`)
var controls = map[string]*template.Template{
	"uuid":      inputTemplate(`pattern="` + model.UUIDPattern + `" placeholder="00000000-0000-0000-0000-000000000000" spellcheck="false"`),
	"timestamp": inputTemplate(`type="datetime-local" step="any"`),
	"decimal":   inputTemplate(`inputmode="decimal"`),
	"integer":   inputTemplate(`inputmode="numeric"`),
	"date":      inputTemplate(`type="date"`),
	"email":     inputTemplate(`type="email"`),
	"checkbox": template.Must(template.New("checkbox").Parse(
		`<input type="hidden" name="{{.Name}}" value="0" autocomplete="off">` +
			inputControl + `type="checkbox"{{if .Checked}} checked{{end}}` + endInput)),
	// HTML drops the first newline after the textarea start tag.
	"textarea": template.Must(template.New("textarea").Parse(
		`<textarea id="{{.ID}}" name="{{.Name}}"{{if .Error}} ` + errorAttributes + "{{end}}>\n{{.Value}}</textarea>")),
}

var selectControl = template.Must(template.New("select").Parse(
	`<select id="{{.ID}}" name="{{.Name}}"{{if .Error}} ` + errorAttributes + `{{end}}>` +
		`{{range .Options}}<option value="{{.Value}}"{{if eq .Value $.Value}} selected{{end}}>{{.Label}}</option>{{end}}</select>`))

// needsText reports a timestamp that a native control would damage. Browsers erase
// offsets, invalid dates and anything finer than a millisecond.
func (f Field) needsText() bool {
	return f.Value != "" && (f.Error != "" || !nativeTimestamp.MatchString(f.Value))
}

// Control renders an input, select or textarea, including a checkbox's
// hidden fallback. Pair it with a label for ID and put any error at ID+"-error".
func (f Field) Control() (template.HTML, error) {
	t := controls[f.Kind]
	if t == nil || f.Kind == "timestamp" && f.needsText() {
		t = textControl
	}
	var out strings.Builder
	out.Grow(len(f.Value) + 128)
	var data any = f
	if len(f.options) > 0 {
		t = selectControl
		data = struct {
			Field
			Options []Option
		}{f, f.options}
	}
	if err := t.Execute(&out, data); err != nil {
		return "", err
	}
	// #nosec G203 -- html/template rendered the entire buffer.
	return template.HTML(out.String()), nil
}
