package mailer

import (
	"context"
	"errors"
	"log/slog"
	"net/mail"
	"slices"
	"strings"
)

// OnlyTo returns a send function that gives mail to the listed addresses and nobody else, for
// a staging system whose database has real customers in it. The list has commas between its
// entries. An entry is an address, or a domain such as @example.org, without its subdomains.
//
// Everyone else is removed from To, Cc and Bcc. A message with nobody left isn't sent, which
// is no error. An empty list is one, so that a missing setting can't let everything through.
//
// OpenDelivery and OpenDeliveryThrough do this for MAIL_ONLY_TO. If you wrap a send function
// yourself, put job.Once in it. Then Once remembers only the messages that somebody got.
func OnlyTo(list string, send func(context.Context, Message) error) (func(context.Context, Message) error, error) {
	if send == nil {
		return nil, errors.New("mailer: missing send function")
	}
	allowed, err := recipientList(list)
	if err != nil {
		return nil, err
	}
	keep := func(people []mail.Address) []mail.Address {
		return slices.DeleteFunc(slices.Clone(people), func(a mail.Address) bool {
			address := strings.ToLower(a.Address)
			at := strings.LastIndexByte(address, '@')
			return !allowed[address] && (at < 0 || !allowed[address[at:]])
		})
	}
	return func(ctx context.Context, m Message) error {
		// "victim@example.net,a@example.org" ends in a listed domain, and a service could split it.
		if _, _, err := m.recipients(); err != nil {
			return notSent{err}
		}
		all := len(m.To) + len(m.Cc) + len(m.Bcc)
		m.To, m.Cc, m.Bcc = keep(m.To), keep(m.Cc), keep(m.Bcc)
		left := len(m.To) + len(m.Cc) + len(m.Bcc)
		if left < all {
			slog.InfoContext(ctx, "mail held back from recipients who aren't listed", "held", all-left, "sent", left)
		}
		if left == 0 {
			return nil
		}
		return send(ctx, m)
	}, nil
}

func recipientList(list string) (map[string]bool, error) {
	allowed := map[string]bool{}
	for entry := range strings.SplitSeq(list, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		address := entry
		if strings.HasPrefix(entry, "@") {
			address = "anyone" + entry
		}
		if !ValidAddress(address) {
			return nil, errors.New("mailer: the list of recipients has an invalid address")
		}
		allowed[strings.ToLower(entry)] = true
	}
	if len(allowed) == 0 {
		return nil, errors.New("mailer: the list of recipients is empty")
	}
	return allowed, nil
}
