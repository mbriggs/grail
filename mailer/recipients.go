package mailer

import (
	"errors"
	"net/mail"
	"strings"
)

// Destinations returns the bare envelope addresses in To, Cc, Bcc order.
// Give these to the transport separately from Encode's public message.
// The result includes blind recipients and must stay private.
func (m Message) Destinations() ([]string, error) {
	_, dest, err := m.recipients()
	return dest, err
}

func (m Message) recipients() (string, []string, error) {
	to := m.To
	if m.Recipient != "" || m.RecipientName != "" {
		if len(to) > 0 {
			return "", nil, errors.New("mailer: use Recipient or To, not both")
		}
		to = []mail.Address{{Address: m.Recipient, Name: m.RecipientName}}
	}
	var headers strings.Builder
	var dest []string
	for _, group := range []struct {
		header string
		list   []mail.Address
	}{{"To: ", to}, {"Cc: ", m.Cc}, {"", m.Bcc}} {
		for j, a := range group.list {
			encoded, err := address(a.Address, a.Name)
			if err != nil {
				return "", nil, err
			}
			dest = append(dest, a.Address)
			if group.header == "" {
				continue
			}
			if j == 0 {
				headers.WriteString(group.header)
			} else {
				headers.WriteString(",\r\n ")
			}
			headers.WriteString(encoded)
			if j == len(group.list)-1 {
				headers.WriteString("\r\n")
			}
		}
	}
	if len(dest) == 0 {
		return "", nil, errors.New("mailer: missing recipient")
	}
	return headers.String(), dest, nil
}
