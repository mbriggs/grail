package opengraph

import (
	"html/template"
	"net"
	"strings"

	"github.com/mbriggs/grail/richtext"
)

const ContentType = "application/vnd.actiontext.opengraph-embed"

// ForHost prepares a snapshot for readers' browsers. A remote page can
// name Campfire itself as its canonical link or image, even after a
// successful fetch. Never ask readers to load those with their sessions.
func (p Preview) ForHost(host string) Preview {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	p.URL = external(p.URL, host)
	p.Image = external(p.Image, host)
	p.Title = richtext.Truncate(p.Title, 280, "…")
	p.Description = richtext.Truncate(p.Description, 560, "…")
	return p
}

func external(raw, host string) string {
	u := location(raw)
	if u == nil || strings.ContainsAny(raw, "\\\r\n\t") {
		return ""
	}
	name := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if strings.EqualFold(name, strings.TrimSuffix(host, ".")) || !strings.Contains(name, ".") {
		return ""
	}
	// Only plain DNS labels, including ASCII punycode. A browser can
	// reinterpret a numeric final label as an IPv4 address.
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '-') {
			return ""
		}
	}
	last := name[strings.LastIndexByte(name, '.')+1:]
	if strings.HasPrefix(last, "0x") || !strings.ContainsAny(last, "abcdefghijklmnopqrstuvwxyz") {
		return ""
	}
	return raw
}

// HTML emits inline content, including in a paragraph in the editor.
// Rebuild it from verified fields on every display.
func (p Preview) HTML() template.HTML {
	escape := template.HTMLEscapeString
	title := escape(p.Title)
	if external(p.URL, "") != "" {
		title = `<a href="` + escape(p.URL) + `" rel="noreferrer" target="_blank">` + title + `</a>`
	}
	class, image := "og-embed", ""
	if external(p.Image, "") != "" {
		if strings.HasPrefix(p.Image, "https://pbs.twimg.com/profile_images/") {
			class += " og-embed--twitter-avatar"
		}
		image = `<span class="og-embed__image"><img src="` + escape(p.Image) + `" class="image center" alt=""></span>`
	}
	// #nosec G203 -- Classes are constants. Title, description and validated web URLs are escaped above or at insertion.
	//grail:ignore raw-html-sink classes are constants and fields are escaped above
	return template.HTML(`<span class="` + class + `"><span class="og-embed__content"><span class="og-embed__title">` + title +
		`</span><span class="og-embed__description">` + escape(p.Description) + `</span></span>` + image + `</span>`)
}

// Matches reports whether a lone pasted link duplicates the card.
func (p Preview) Matches(text string) bool {
	return p.URL != "" && normalized(p.URL) == normalized(strings.TrimSpace(text))
}

func normalized(raw string) string {
	if u := location(raw); u != nil && (u.Host == "twitter.com" || u.Host == "x.com") {
		u.Host = "twitter.com"
		u.RawQuery = ""
		u.ForceQuery = false
		return u.String()
	}
	return raw
}
