package opengraph

import (
	"slices"
	"strings"

	"github.com/mbriggs/grail/richtext"
	"golang.org/x/net/html"
)

const ContentType = "application/vnd.actiontext.opengraph-embed"

// FromAttachment reads Once's Trix fields or Lexxy's content markup.
// Only the text and two independently checked URLs reach the new card.
func FromAttachment(a richtext.Attachment, host string) Preview {
	if a.ContentType != ContentType || host == "" {
		return Preview{}
	}
	if strings.TrimSpace(a.Filename) != "" {
		return Preview{Title: a.Filename, Description: a.Caption, URL: a.Href, Image: a.URL}.ForHost(host)
	}
	doc, err := html.Parse(strings.NewReader(a.Content))
	if err != nil {
		return Preview{}
	}
	title := find(doc, "", "og-embed__title")
	var p Preview
	if link := find(title, "a", ""); link != nil {
		p.URL = attr(link, "href")
		title = link
	}
	p.Title = text(title)
	p.Description = text(find(doc, "", "og-embed__description"))
	if image := find(find(doc, "", "og-embed__image"), "img", ""); image != nil {
		p.Image = attr(image, "src")
	}
	return p.ForHost(host)
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == key {
			return a.Val
		}
	}
	return ""
}

func find(root *html.Node, tag, class string) *html.Node {
	if root == nil {
		return nil
	}
	for n := range root.Descendants() {
		if n.Type != html.ElementNode || n.Namespace != "" {
			continue
		}
		if tag != "" && tag == n.Data || class != "" && slices.Contains(strings.Fields(attr(n, "class")), class) {
			return n
		}
	}
	return nil
}

func text(root *html.Node) string {
	if root == nil {
		return ""
	}
	var b strings.Builder
	for n := range root.Descendants() {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
	}
	return strings.TrimSpace(b.String())
}
