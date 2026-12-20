package richtext

import (
	"encoding/json/v2"
	"errors"

	"golang.org/x/net/html"
)

// Attachment contains untrusted fields from an unsigned Action Text tag
// or Trix figure. Content may itself be HTML.
type Attachment struct {
	ContentType string `json:"contentType"`
	Content     string `json:"content"`
	Filename    string `json:"filename"`
	Caption     string `json:"caption"`
	Href        string `json:"href"`
	URL         string `json:"url"`
}

// Import converts unsigned attachments in an archived fragment to local
// tokens. The callback must validate the fields before signing. Returning
// an empty token leaves an unavailable slot. Existing tokens pass through
// unchanged, even invalid ones. Scan the result before use. Never apply
// archive privileges to live submissions.
func Import(source string, sign func(Attachment) (string, error)) (string, error) {
	return LinkPolicy{}.Import(source, sign)
}

// Import applies this link policy while converting archived attachments.
func (p LinkPolicy) Import(source string, sign func(Attachment) (string, error)) (string, error) {
	if sign == nil {
		return "", errors.New("richtext: missing attachment importer")
	}
	w := writer{links: p, importer: sign, attachment: func(string, Inline) (slot, error) { return slot{retain: true}, nil }}
	out, err := w.parse(source)
	return string(out.HTML), err
}

func (w *writer) unsigned(n *html.Node, a Attachment) error {
	if w.importer == nil {
		return w.slot(n, "")
	}
	token, err := w.importer(a)
	if err != nil {
		return err
	}
	return w.slot(n, token)
}

func (w *writer) actionText(n *html.Node) error {
	for _, attr := range n.Attr {
		if attr.Namespace == "" && attr.Key == "sgid" {
			if attr.Val != "" || w.importer == nil {
				return w.slot(n, attr.Val)
			}
			break
		}
	}
	if w.importer == nil {
		return w.slot(n, "")
	}
	return w.unsigned(n, attachmentAttributes(n))
}

func attachmentAttributes(n *html.Node) Attachment {
	var a Attachment
	for _, attr := range n.Attr {
		if attr.Namespace != "" {
			continue
		}
		switch attr.Key {
		case "content-type":
			a.ContentType = attr.Val
		case "filename":
			a.Filename = attr.Val
		case "caption":
			a.Caption = attr.Val
		case "content":
			a.Content = attr.Val
		case "href":
			a.Href = attr.Val
		case "url":
			a.URL = attr.Val
		}
	}
	return a
}

func (w *writer) figure(n *html.Node, raw string) error {
	if w.attachment == nil {
		return nil
	}
	var ref struct {
		SGID string `json:"sgid"`
	}
	if json.Unmarshal([]byte(raw), &ref) != nil {
		return w.slot(n, "")
	}
	if ref.SGID != "" || w.importer == nil {
		return w.slot(n, ref.SGID)
	}
	var a Attachment
	if json.Unmarshal([]byte(raw), &a) != nil {
		return w.slot(n, "")
	}
	for _, attr := range n.Attr {
		if attr.Namespace != "" || attr.Key != "data-trix-attributes" {
			continue
		}
		composed := attr.Val
		var extra struct {
			Caption *string `json:"caption"`
		}
		if json.Unmarshal([]byte(composed), &extra) != nil {
			return w.slot(n, "")
		}
		if extra.Caption != nil {
			a.Caption = *extra.Caption
		}
	}
	return w.unsigned(n, a)
}
