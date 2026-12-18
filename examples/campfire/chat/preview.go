package chat

import (
	"context"
	"html/template"
	"time"

	"github.com/mbriggs/grail/examples/campfire/opengraph"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/richtext"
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

// Only the stored-message reader upgrades unsigned Once cards. A live
// submission always goes straight to signature verification.
func (keys attachmentKeys) importCard(host, source string) (string, error) {
	return messageLinks.Import(source, func(a richtext.Attachment) (string, error) {
		card := opengraph.FromAttachment(a, host)
		if card.Title == "" {
			return "", nil
		}
		token, err := keys.preview.Sign(card, time.Time{})
		return "preview." + token, err
	})
}
