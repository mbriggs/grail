package mailer

import (
	"errors"
	"net/mail"
	"strings"
)

var errThread = errors.New("mailer: invalid thread identifiers")

// WithParent returns a copy whose thread headers follow the incoming
// message. It never changes recipients, sender, subject or body.
// A missing Message-ID starts a new thread. Use a parsed mail.Header
// with canonical keys and unfolded values.
func (m Message) WithParent(h mail.Header) (Message, error) {
	m.InReplyTo, m.References = "", nil
	parent, err := headerIDs(h, "Message-Id")
	if err != nil || len(parent) > 1 {
		return Message{}, errThread
	}
	if len(parent) == 0 {
		return m, nil
	}
	refs, err := headerIDs(h, "References")
	if err != nil {
		return Message{}, err
	}
	if len(refs) == 0 {
		refs, err = headerIDs(h, "In-Reply-To")
		if err != nil {
			return Message{}, err
		}
		if len(refs) > 1 {
			refs = nil
		}
	}
	m.InReplyTo = parent[0]
	refs = append(refs, parent[0])
	m.References = refs
	return m, nil
}

func headerIDs(h mail.Header, key string) ([]string, error) {
	values := h[key]
	if len(values) == 0 {
		return nil, nil
	}
	if len(values) != 1 || strings.ContainsAny(values[0], "\r\n") {
		return nil, errThread
	}
	ids := strings.FieldsFunc(values[0], func(r rune) bool { return r == ' ' || r == '\t' })
	if len(ids) == 0 {
		return nil, errThread
	}
	for i, raw := range ids {
		if len(raw) < 3 || raw[0] != '<' || raw[len(raw)-1] != '>' {
			return nil, errThread
		}
		ids[i] = raw[1 : len(raw)-1]
		if !validID(ids[i]) {
			return nil, errThread
		}
	}
	return ids, nil
}

func validID(id string) bool { return ValidAddress(id) && !nonASCII(id) }

func (m Message) checkThread() error {
	if m.InReplyTo != "" && !validID(m.InReplyTo) {
		return errThread
	}
	for _, id := range m.References {
		if !validID(id) {
			return errThread
		}
	}
	return nil
}
