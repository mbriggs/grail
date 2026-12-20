// Package opengraph builds optional Campfire previews for pasted links.
package opengraph

import (
	"bytes"
	"cmp"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

type Preview struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	URL         string `json:"url"`
	Image       string `json:"image,omitempty"`
}

func document(body []byte) Preview {
	var p Preview
	z := html.NewTokenizer(bytes.NewReader(body))
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			break
		}
		if kind != html.StartTagToken && kind != html.SelfClosingTagToken {
			continue
		}
		tag, more := z.TagName()
		if string(tag) != "meta" || !more {
			continue
		}
		key, content := metadata(z)
		if strings.TrimSpace(content) == "" {
			continue
		}
		switch key {
		case "og:title":
			p.Title = content
		case "og:description":
			p.Description = content
		case "og:url":
			p.URL = content
		case "og:image":
			p.Image = content
		}
	}
	p.Title = plain(p.Title)
	p.Description = plain(p.Description)
	return p
}

func metadata(z *html.Tokenizer) (string, string) {
	var property, name, content string
	for {
		k, v, more := z.TagAttr()
		switch string(k) {
		case "property":
			property = string(v)
		case "name":
			name = string(v)
		case "content":
			content = string(v)
		}
		if !more {
			return cmp.Or(property, name), content
		}
	}
}

const c1 = "[\u0080-\u009f]"

// UTF-8 read as Latin-1 can leave a lead byte followed by C1 controls.
// Drop those fragments without discarding other non-ASCII text.
var brokenText = regexp.MustCompile(
	"[\u00c2-\u00df]" + c1 + "|" +
		"[\u00e0-\u00ef]" + c1 + "{2}|" +
		"[\u00f0-\u00f4]" + c1 + "{3}|" + c1)

// Metadata can itself contain entity-encoded markup. Extract only text,
// even inside script elements, as Action View's strip_tags does.
func plain(value string) string {
	var b strings.Builder
	z := html.NewTokenizer(strings.NewReader(value))
	for {
		switch z.Next() {
		case html.ErrorToken:
			text := strings.ToValidUTF8(b.String(), "")
			return strings.TrimSpace(brokenText.ReplaceAllString(text, ""))
		case html.TextToken:
			b.Write(z.Text())
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken, html.CommentToken, html.DoctypeToken:
			// Only text contributes to the preview.
		}
	}
}
