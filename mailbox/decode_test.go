package mailbox_test

import (
	"errors"
	"net/mail"
	"strings"
	"testing"

	"github.com/mbriggs/grail/mailbox"
)

func TestMIMEPublicLimits(t *testing.T) {
	const body = "--b\r\nContent-Type: text/plain\r\n\r\nx\r\n--b\r\nContent-Type: text/html\r\n\r\ny\r\n--b--\r\nepilogue"
	message := func() *mail.Message {
		return &mail.Message{Header: mail.Header{"Content-Type": {"multipart/alternative; boundary=b"}}, Body: strings.NewReader(body)}
	}
	limits := mailbox.MIME{MaxBytes: 2, MaxParts: 3, MaxBodyBytes: int64(len(body))}
	parts, err := limits.Decode(message())
	if err != nil || len(parts) != 2 || parts[0].Kind != "text/plain" || string(parts[1].Data) != "y" {
		t.Fatal(parts, err)
	}
	for _, enc := range []string{"7bit", "8BIT"} {
		msg := message()
		msg.Header["Content-Transfer-Encoding"] = []string{enc}
		msg.Body = strings.NewReader(strings.Replace(body, "text/plain", "text/plain\r\nContent-Disposition: inline; size=1; creation-date=\"Wed, 12 Feb 1997 16:29:51 -0500\"", 1))
		parts, err = (mailbox.MIME{}).Decode(msg)
		if err != nil || len(parts) != 2 || string(parts[0].Data) != "x" {
			t.Fatal(enc, parts, err)
		}
	}
	for _, short := range []mailbox.MIME{{MaxBytes: 1}, {MaxParts: 2}, {MaxBodyBytes: int64(len(body) - 1)}} {
		if partial, decodeErr := short.Decode(message()); partial != nil || !errors.Is(decodeErr, mailbox.ErrBounce) {
			t.Fatalf("partial result for %+v: %v, %v", short, partial, decodeErr)
		}
	}
	retry := errors.New("retry write")
	calls := 0
	err = limits.Walk(message(), func(p mailbox.Part) error { calls++; return retry })
	if !errors.Is(err, retry) || calls != 1 {
		t.Fatal(calls, err)
	}
	for _, bad := range []mailbox.MIME{{MaxBytes: -1}, {MaxParts: 129}, {MaxBodyBytes: -1}} {
		if _, err := bad.Decode(message()); err == nil || errors.Is(err, mailbox.ErrBounce) {
			t.Fatal("invalid configuration classified as bad mail", bad, err)
		}
	}
}
