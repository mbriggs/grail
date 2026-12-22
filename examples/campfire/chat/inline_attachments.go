package chat

import (
	"html/template"
	"strings"

	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/opengraph"
	"github.com/mbriggs/grail/richtext"
	"github.com/mbriggs/grail/storage"
)

// inlineAttachment is one verified reference in a message body. To add a
// kind, implement it and extend inlineMedia.attachment, the token prefixes in
// attachments.scan and the room check in the attachmentLabels query.
type inlineAttachment interface {
	// missing replaces a reference the reader cannot see.
	missing() string
	// plain is the text for quotes, notifications and webhooks.
	plain(label string) string
	editor(label string) (contentType string, markup template.HTML)
	// display is never called inside code. Check InLink before adding a link.
	display(ref richtext.Inline) template.HTML
}

// inlineMedia holds the details loaded for a whole page of messages.
type inlineMedia struct {
	previews
	fileSizes map[string]int64
	images    map[string]inlineImage
}

// attachment maps an ID from attachments.scan to its kind. A mention is a
// bare numeric user ID, which is all Campfire signs for that purpose. Every
// other kind gets its prefix from scan, so an unknown prefix is a bug here.
func (m inlineMedia) attachment(id string) inlineAttachment {
	kind, key, prefixed := strings.Cut(id, ":")
	if !prefixed {
		return mentionAttachment{id: id, avatar: m.images[id]}
	}
	switch kind {
	case "emoji":
		return customEmoji{id: key}
	case "file":
		return fileAttachment{size: m.fileSizes[id]}
	case "preview":
		return previewAttachment{m.previews[id]}
	}
	panic("chat: unknown inline attachment " + kind)
}

func (m inlineMedia) missingAttachment(id string) string { return m.attachment(id).missing() }

func (m inlineMedia) displayAttachment(ref richtext.Inline) (template.HTML, error) {
	if ref.InCode {
		return "", nil
	}
	return m.attachment(ref.ID).display(ref), nil
}

type mentionAttachment struct {
	id     string
	avatar inlineImage
}

func (mentionAttachment) missing() string           { return "@someone" }
func (mentionAttachment) plain(label string) string { return "@" + label }
func (m mentionAttachment) editor(label string) (string, template.HTML) {
	return "application/vnd.campfire.mention", mention(m.id, label, m.avatar, false)
}
func (m mentionAttachment) display(ref richtext.Inline) template.HTML {
	return mention(m.id, ref.Label, m.avatar, !ref.InLink)
}

type customEmoji struct{ id string }

func (customEmoji) missing() string           { return "☒" }
func (customEmoji) plain(label string) string { return label }
func (e customEmoji) editor(label string) (string, template.HTML) {
	return "application/vnd.campfire.custom-emoji", emojiAttachment(e.id, label)
}
func (e customEmoji) display(ref richtext.Inline) template.HTML {
	return emojiImageTag(e.id, ref.Label)
}

type fileAttachment struct{ size int64 }

func (fileAttachment) missing() string           { return "[file unavailable]" }
func (fileAttachment) plain(label string) string { return label }
func (fileAttachment) editor(label string) (string, template.HTML) {
	return "application/vnd.campfire.file", escapedText(label)
}
func (f fileAttachment) display(ref richtext.Inline) template.HTML {
	return `<span class="attachment__name">` + escapedText(ref.Label) +
		`</span> <span class="attachment__size">` + escapedText(storage.HumanSize(f.size)) + `</span>`
}

type previewAttachment struct{ card opengraph.Preview }

func (previewAttachment) missing() string     { return "@someone" }
func (previewAttachment) plain(string) string { return "" }
func (p previewAttachment) editor(string) (string, template.HTML) {
	return opengraph.ContentType, p.card.HTML()
}
func (p previewAttachment) display(ref richtext.Inline) template.HTML {
	if ref.InLink {
		return ""
	}
	return p.card.HTML()
}

// escapedText is valid in HTML text and quoted attribute values. Any
// URL must already be an application path before it is escaped.
func escapedText(text string) template.HTML {
	// #nosec G203 -- Convert only the result of html/template escaping.
	return template.HTML(template.HTMLEscapeString(text))
}

func emojiImageTag(id, label string) template.HTML {
	alt := escapedText(label)
	return `<img class="custom-emoji" src="` + paths.EmojisPath + `/` + escapedText(id) + `" alt="` + alt + `" title="` + alt + `" loading="lazy">`
}

func emojiAttachment(number, label string) template.HTML {
	return emojiImageTag(number, label) + `<span class="for-screen-reader" aria-hidden="true">` + escapedText(label) + `</span>`
}

type inlineImage struct{ src, title string }

func mention(number, name string, avatar inlineImage, link bool) template.HTML {
	id, label := escapedText(number), escapedText(name)
	image := `<img src="` + escapedText(avatar.src) + `" alt="" width="18" height="18">`
	if link {
		image = `<a href="` + paths.UsersPath + "/" + id + `" title="` + escapedText(avatar.title) + `" aria-label="Profile of ` + label + `">` + image + `</a>`
	}
	return `<span class="mention" data-mention="` + id + `">` + image + label + `</span>`
}
