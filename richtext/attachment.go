package richtext

import (
	"encoding/json/v2"

	"golang.org/x/net/html"
)

func (w *writer) actionText(n *html.Node) error {
	for _, attr := range n.Attr {
		if attr.Namespace == "" && attr.Key == "sgid" {
			return w.slot(n, attr.Val)
		}
	}
	return w.slot(n, "")
}

func (w *writer) figure(n *html.Node, raw string) error {
	if !w.keepsAttachments() {
		return nil
	}
	var ref struct {
		SGID string `json:"sgid"`
	}
	if json.Unmarshal([]byte(raw), &ref) != nil {
		return w.slot(n, "")
	}
	return w.slot(n, ref.SGID)
}
