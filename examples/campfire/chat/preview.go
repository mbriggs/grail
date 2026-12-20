package chat

import (
	"context"
	"html/template"
	"time"

	"github.com/mbriggs/grail/examples/campfire/opengraph"
	"github.com/mbriggs/grail/record/sqlite"
)

// LinkPreview carries a signed snapshot. Neither posting nor viewing a
// message needs to contact the remote site again.
type LinkPreview struct {
	opengraph.Preview
	SGID    string        `json:"sgid"`
	Content template.HTML `json:"content"`
}

func PreviewLink(ctx context.Context, db sqlite.DB, host string, preview opengraph.Preview) (LinkPreview, error) {
	keys, err := attachmentSigners(ctx, db)
	if err != nil {
		return LinkPreview{}, err
	}
	card := preview.ForHost(host)
	token, err := keys.preview.Sign(card, time.Time{})
	if err != nil {
		return LinkPreview{}, err
	}
	return LinkPreview{card, "preview." + token, card.HTML()}, nil
}

type previews map[string]opengraph.Preview

func (cards previews) plainText(id, label string) string {
	if _, ok := cards[id]; ok {
		return ""
	}
	return label
}
