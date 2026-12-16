package mailbox

import (
	"io"
	"mime"
	"net/mail"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

// RecipientList contains untrusted routing addresses. It may include
// blind recipients. Never copy it into a reply or use it as authorization.
type RecipientList []*mail.Address

func (RecipientList) String() string        { return "mailbox.RecipientList[redacted]" }
func (list RecipientList) GoString() string { return list.String() }

// Contains matches the whole address case-insensitively, like an Action
// Mailbox string route. It ignores display names.
func (list RecipientList) Contains(target string) bool {
	for _, a := range list {
		if a != nil && strings.EqualFold(a.Address, target) {
			return true
		}
	}
	return false
}

// Recipients reads the canonical headers of a net/mail message in To,
// Cc, Bcc, X-Original-To, X-Forwarded-To order. Repeated forwarding
// fields each name one recipient. Duplicate standard fields and invalid
// address lists return ErrBounce without a partial list.
func Recipients(h mail.Header) (RecipientList, error) {
	parser := mail.AddressParser{WordDecoder: &mime.WordDecoder{CharsetReader: recipientCharset}}
	var list RecipientList
	for _, key := range []string{"To", "Cc", "Bcc"} {
		fields := h[key]
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 1 {
			return nil, ErrBounce
		}
		if strings.Trim(fields[0], " \t") == "" {
			continue
		}
		addresses, err := parser.ParseList(fields[0])
		if err != nil {
			return nil, ErrBounce
		}
		list = append(list, addresses...)
	}
	for _, key := range []string{"X-Original-To", "X-Forwarded-To"} {
		for _, field := range h[key] {
			a, err := parser.Parse(field)
			if err != nil {
				return nil, ErrBounce
			}
			list = append(list, a)
		}
	}
	for _, a := range list {
		if !validRecipientText(a.Address) || !validRecipientText(a.Name) {
			return nil, ErrBounce
		}
	}
	return list, nil
}

func validRecipientText(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsAny(s, "\r\n\x00")
}

// The standard decoder handles UTF-8, ASCII and ISO-8859-1.
func recipientCharset(label string, src io.Reader) (io.Reader, error) {
	if label == "windows-1252" {
		return charmap.Windows1252.NewDecoder().Reader(src), nil
	}
	return nil, ErrBounce
}
