package richtext

import (
	"html/template"
	"regexp"
	"slices"
	"testing"
)

func TestReplaceText(t *testing.T) {
	const protected = `<a href="https://example.com/:link:">go</a><pre>
<code>:nested:</code>:still:</pre><code><b>:literal:</b></code>`
	const source = protected + `&lt;script&gt; &#58;icon: &amp; :unknown: :icon:`
	var calls []string
	got := ReplaceText(source, regexp.MustCompile(`:[a-z]+:`), func(code string) template.HTML {
		calls = append(calls, code)
		if code == ":icon:" {
			return `<b>:inserted:</b>`
		}
		return ""
	})
	if got != protected+`&lt;script&gt; <b>:inserted:</b> &amp; :unknown: <b>:inserted:</b>` || !slices.Equal(calls, []string{":icon:", ":unknown:", ":icon:"}) {
		t.Fatal(got, calls)
	}
}
