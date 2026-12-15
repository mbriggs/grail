package mailer

import (
	"crypto/rand"
	"errors"
	"html/template"
	"regexp"
)

// Inline assigns a content ID before rendering. Keep the attachment with
// the message or override ContentID before rendering to retry across jobs.
func Inline(name, mediaType string, data []byte) Attachment {
	return Attachment{Name: name, Type: mediaType, Data: data, ContentID: rand.Text() + "@grail.invalid"}
}

// Use the same spelling on the wire and in HTML, without escapes or brackets.
var contentID = regexp.MustCompile(`^[a-zA-Z0-9_-]+(\.[a-zA-Z0-9_-]+)*@[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?)*$`)

// URL returns the cid reference for an inline part. Ordinary downloads
// have no content ID and cannot be referenced from a view.
func (f Attachment) URL() (template.URL, error) {
	if len(f.ContentID) > 980 || !contentID.MatchString(f.ContentID) {
		return "", errors.New("invalid attachment content ID")
	}
	return template.URL("cid:" + f.ContentID), nil
}

func (m Message) inlineCount() (int, error) {
	var seen map[string]bool
	for _, f := range m.Attachments {
		if f.ContentID == "" {
			continue
		}
		if m.HTML == "" {
			return 0, errors.New("inline attachment requires HTML")
		}
		if _, err := f.URL(); err != nil {
			return 0, err
		}
		if seen[f.ContentID] {
			return 0, errors.New("duplicate attachment content ID")
		}
		if seen == nil {
			seen = make(map[string]bool)
		}
		seen[f.ContentID] = true
	}
	return len(seen), nil
}
