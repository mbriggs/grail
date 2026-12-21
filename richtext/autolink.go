package richtext

import (
	"html/template"
	"net/url"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

// Match adjacent email fragments as one candidate. Otherwise inserting
// an anchor can expose a new address at the start of the next text node.
var linkText = regexp.MustCompile(`(?i)(?:^|[\s\p{Z}(\[{"<“])((?:https?://|www\.)[^\s\p{Z}<>"\x00-\x1f]+|(?:[a-z0-9._+'-]+@)+[a-z0-9-]+(?:\.[a-z0-9-]+)+)`)

// AutoLink makes HTTP(S) URLs, www addresses and, with Mailto enabled,
// email addresses clickable in rendered rich text. It skips anchors, code,
// preformatted blocks and attributes. Use it only for display.
func (p LinkPolicy) AutoLink(markup template.HTML) template.HTML {
	// A character reference can hide any of the three markers.
	if !strings.ContainsAny(string(markup), ":@.&") {
		return markup
	}
	return replaceOutside(markup, linkText, func(match string) template.HTML {
		raw := linkText.FindStringSubmatch(match)[1]
		label := trimLink(raw)
		href := label
		if !strings.Contains(label, "://") {
			if !strings.HasPrefix(strings.ToLower(label), "www.") && strings.Contains(label, "@") {
				href = "mailto:" + label
			} else {
				href = "http://" + label
			}
		}
		if !p.accept(href) {
			return ""
		}
		if strings.HasPrefix(href, "mailto:") {
			href = "mailto:" + url.PathEscape(label)
		}
		// #nosec G203 -- The policy approved the URL. Escape it and every text segment before adding the fixed anchor.
		return template.HTML(html.EscapeString(strings.TrimSuffix(match, raw)) +
			`<a href="` + html.EscapeString(href) + `" target="_blank" rel="noopener noreferrer">` +
			html.EscapeString(label) + `</a>` + html.EscapeString(raw[len(label):]))
	}, "a", "pre", "code")
}

func trimLink(raw string) string {
	extra := map[byte]int{}
	for i, end := range []byte(")]}") {
		extra[end] = strings.Count(raw, string(end)) - strings.Count(raw, string("([{"[i]))
	}
	for len(raw) > 0 {
		last := raw[len(raw)-1]
		if extra[last] > 0 {
			extra[last]--
		} else if !strings.ContainsRune(".,!?:'", rune(last)) {
			break
		}
		raw = raw[:len(raw)-1]
	}
	return raw
}
