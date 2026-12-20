// Package deliveries captures local messages in the transaction that completes a job.
package deliveries

import (
	"errors"
	"net/mail"

	"github.com/mbriggs/grail/mailer"
)

// The capture tables store a lone recipient in scalar columns so that
// simple deliveries survive rollback of the recipient-list migration.
func captureTo(to []mail.Address) (mail.Address, []mail.Address) {
	if len(to) == 1 {
		return to[0], nil
	}
	return mail.Address{}, to
}

func restoreTo(m *mailer.Message, single mail.Address) error {
	if single == (mail.Address{}) {
		return nil
	}
	if len(m.To) != 0 || single.Address == "" {
		return errors.New("mailer: inconsistent captured recipients")
	}
	m.To = []mail.Address{single}
	return nil
}
