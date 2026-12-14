package accept

import (
	"net/http"
	"strings"
	"testing"
)

func FuzzQuotedParameter(f *testing.F) {
	f.Add("x,application/json,z")
	f.Add(`a\",application/json,x`)
	f.Fuzz(func(t *testing.T, value string) {
		escaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(value)
		html := `text/html;profile="` + escaped + `"`
		h := http.Header{"Accept": {html}}
		if Prefers(h, "application/json") {
			t.Fatal("quoted text selected JSON")
		}
		h.Set("Accept", html+";q=0.2, application/json;q=0.8")
		if !Prefers(h, "application/json") {
			t.Fatal("quoted text hid JSON")
		}
	})
}
