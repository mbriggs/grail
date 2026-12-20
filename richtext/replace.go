package richtext

import (
	"html/template"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/html"
)

// ReplaceText substitutes matches in rendered rich text outside pre and code.
// Supply trusted display markup and return trusted inline HTML. The callback
// receives decoded text. An empty result leaves the match as text.
// Attribute values and inserted fragments are never searched.
func ReplaceText(markup template.HTML, pattern *regexp.Regexp, render func(string) template.HTML) template.HTML {
	return replaceOutside(markup, pattern, render, "pre", "code")
}

func replaceOutside(markup template.HTML, pattern *regexp.Regexp, render func(string) template.HTML, excluded ...string) template.HTML {
	tokens := html.NewTokenizer(strings.NewReader(string(markup)))
	var out strings.Builder
	depth := 0
	for {
		kind := tokens.Next()
		raw := string(tokens.Raw())
		switch kind {
		case html.ErrorToken:
			// #nosec G203 -- Keep trusted input markup. replaceRun escapes text around trusted replacements.
			return template.HTML(out.String())
		case html.SelfClosingTagToken, html.CommentToken, html.DoctypeToken:
			// Pass these through without changing the excluded element depth.
		case html.StartTagToken, html.EndTagToken:
			name, _ := tokens.TagName()
			if slices.Contains(excluded, string(name)) {
				if kind == html.StartTagToken {
					depth++
				} else if depth > 0 {
					depth--
				}
			}
		case html.TextToken:
			if depth == 0 {
				raw = replaceRun(raw, pattern, render)
			}
		}
		out.WriteString(raw)
	}
}

func replaceRun(raw string, pattern *regexp.Regexp, render func(string) template.HTML) string {
	text := html.UnescapeString(raw)
	var out strings.Builder
	start := 0
	for _, bounds := range pattern.FindAllStringIndex(text, -1) {
		if fragment := render(text[bounds[0]:bounds[1]]); fragment != "" {
			out.WriteString(html.EscapeString(text[start:bounds[0]]))
			out.WriteString(string(fragment))
			start = bounds[1]
		}
	}
	if out.Len() == 0 {
		return raw
	}
	out.WriteString(html.EscapeString(text[start:]))
	return out.String()
}
