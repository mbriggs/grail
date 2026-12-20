package deliveries

import (
	"net/mail"
	"testing"

	"github.com/mbriggs/grail/mailer"
)

func TestRecipientMigration(t *testing.T) {
	a := mail.Address{Name: "Ada", Address: "a@example.org"}
	single, list := captureTo([]mail.Address{a})
	m := mailer.Message{To: list}
	if err := restoreTo(&m, single); err != nil || len(m.To) != 1 || m.To[0] != a {
		t.Fatal(m.To, err)
	}
	if restoreTo(&m, a) == nil {
		t.Fatal("accepted overlapping recipient formats")
	}
}
