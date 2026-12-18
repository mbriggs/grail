package web

import (
	"context"
	"fmt"
	"html/template"
	"strconv"
	"strings"

	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/richtext"
	"github.com/mbriggs/grail/signed"
)

// Saved attachments use canonical lower-case tags.
func hasSlots(m chat.Message) bool { return strings.Contains(m.BodyHtml, "<action-text-attachment") }

func (images *emojiImages) inlineDisplay(doc richtext.Document, room int64, visible chat.Inline) (richtext.Content, error) {
	return doc.DisplayWith(visible.Labels, chat.Unavailable, func(ref richtext.Inline) (template.HTML, error) {
		gid, label := ref.ID, ref.Label
		if file, ok := strings.CutPrefix(gid, "gid://campfire/MessageFile/"); ok {
			if message, ok := visible.Previews[gid]; ok {
				return template.HTML(fmt.Sprintf(`<img loading="lazy" alt="%s" src="/rooms/%d/messages/%d/preview?file=%s">`, template.HTMLEscapeString(label), room, message, template.HTMLEscapeString(file))), nil
			}
			return template.HTML(`<span class="quoted-file">` + template.HTMLEscapeString(label) + `</span>`), nil
		}
		if raw, ok := strings.CutPrefix(gid, "gid://campfire/CustomEmoji/"); ok {
			id, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				return "", err
			}
			// Reuse the resolved identity for emoji-only sizing, including
			// pages with no literal shortcodes to look up.
			if *images == nil {
				*images = emojiImages{}
			}
			(*images)[label] = id
			return images.Text(label), nil
		}
		return "", nil
	})
}

// Resolve before rendering any article. The map is request-local and
// contains only messages with signed slots. Pass nil for editor markup.
func inlineBodies(ctx context.Context, db record.DB, links *signed.Verifier[string], messages []chat.Message, images *emojiImages) (map[int64]richtext.Content, error) {
	var sources []string
	var indexes []int
	for i, m := range messages {
		if hasSlots(m) {
			sources = append(sources, m.BodyHtml)
			indexes = append(indexes, i)
		}
	}
	if len(sources) == 0 {
		return nil, nil
	}
	docs, err := richtext.ScanMany(sources, links.Verify)
	if err != nil {
		return nil, err
	}
	refs := map[int64][]string{}
	for i, doc := range docs {
		room := messages[indexes[i]].RoomID
		refs[room] = append(refs[room], doc.References()...)
	}
	visible, err := chat.ResolveInline(ctx, db, refs)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]richtext.Content, len(docs))
	for i, doc := range docs {
		m := messages[indexes[i]]
		if images == nil {
			out[m.ID], err = doc.Editor(visible[m.RoomID].Labels, chat.Unavailable)
		} else {
			out[m.ID], err = images.inlineDisplay(doc, m.RoomID, visible[m.RoomID])
		}
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}
