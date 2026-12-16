package main

import (
	"net/mail"
	"reflect"
	"testing"

	"github.com/mbriggs/grail/mailer"
)

func receipt(name string) mailer.Message {
	return mailer.Message{
		ID:          "receipt@shop.test",
		From:        mail.Address{Name: "Shop", Address: "sales@shop.test"},
		To:          []mail.Address{{Name: "Ada", Address: "ada@example.test"}},
		Bcc:         []mail.Address{{Address: "archive@shop.test"}},
		Subject:     "Receipt for " + name,
		Body:        name,
		HTML:        "<b>Paid</b>",
		Attachments: []mailer.Attachment{{Name: "order.bin", Type: "application/octet-stream", Data: []byte{0, 255, 1}}},
	}
}

func checkReceipt(t *testing.T, got []mailer.Message, err error) {
	t.Helper()
	if err != nil || !reflect.DeepEqual(got, []mailer.Message{receipt("Coffee")}) {
		t.Fatalf("captured mail changed during upgrade: %+v, %v", got, err)
	}
}
