// Package opengraph builds optional Campfire previews for pasted links.
package opengraph

import (
	"bytes"
	"cmp"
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

// Metadata can itself contain entity-encoded markup. Extract only text,
// even inside script elements, as Action View's strip_tags does.
func plain(value string) string {
	var b strings.Builder
	z := html.NewTokenizer(strings.NewReader(value))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return strings.TrimSpace(strings.ToValidUTF8(b.String(), ""))
		case html.TextToken:
			b.Write(z.Text())
		}
	}
}
