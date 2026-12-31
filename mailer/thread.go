package mailer

import (
	"errors"
	"net/mail"
	"strings"
)

var errThread = errors.New("mailer: invalid thread identifiers")

// WithParent returns a copy whose thread headers follow the incoming
// message. It never changes recipients, sender, subject or body.
//
// Whoever sent that message controls its headers, and they only group messages on a
// screen. So a parent without one usable Message-ID starts a new thread, unusable
// ancestors are left out, and the error is always nil.
// Use a parsed mail.Header with canonical keys.
func (m Message) WithParent(h mail.Header) (Message, error) {
	m.InReplyTo, m.References = "", nil
	parent := headerIDs(h, "Message-Id")
	if len(parent) != 1 {
		return m, nil
	}
	refs := headerIDs(h, "References")
	if len(refs) == 0 {
		if refs = headerIDs(h, "In-Reply-To"); len(refs) > 1 {
			refs = nil
		}
	}
	m.InReplyTo = parent[0]
	refs = append(refs, parent[0])
	m.References = refs
	return m, nil
}

// headerIDs returns the usable IDs of a header that occurs once. RFC 5322 allows them
// without a space between.
func headerIDs(h mail.Header, key string) (ids []string) {
	if len(h[key]) != 1 {
		return nil
	}
	rest := h[key][0]
	for {
		_, after, found := strings.Cut(rest, "<")
		if !found {
			return ids
		}
		id, next, closed := strings.Cut(after, ">")
		if !closed {
			return ids
		}
		// A stray bracket before it belongs to something else.
		id = id[strings.LastIndexByte(id, '<')+1:]
		if validID(id) {
			ids = append(ids, id)
		}
		rest = next
	}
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
