package mailbox

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/mailer"
)

func FuzzIncomingMIME(f *testing.F) {
	f.Add("Tea\n茶\r\n", []byte{0, 1, 255})
	f.Add("", []byte{})
	f.Add("line \rnext\t", bytes.Repeat([]byte{255}, 58))
	f.Fuzz(func(t *testing.T, body string, data []byte) {
		m := receiptMessage(body, data)
		wire, err := m.Encode(time.Unix(0, 0))
		if !utf8.ValidString(body) {
			if err == nil {
				t.Fatal("invalid text accepted")
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		msg, err := mail.ReadMessage(bytes.NewReader(wire))
		if err != nil || !validContentType(msg.Header) {
			t.Fatalf("rejected generated message: %v", err)
		}
		checkReceipt(t, msg, body, data)
		msg.Header["Content-Type"] = append(msg.Header["Content-Type"], string(data))
		if validContentType(msg.Header) {
			t.Fatal("duplicate MIME declaration accepted")
		}
	})
}

func receiptMessage(body string, data []byte) mailer.Message {
	return mailer.Message{ID: "order@shop.test", From: "store@shop.test", Recipient: "ada@shop.test", Subject: "Order", Body: body,
		Attachments: []mailer.Attachment{{Name: "receipt.bin", Type: "application/octet-stream", Data: data}},
	}
}

func checkReceipt(t *testing.T, msg *mail.Message, body string, data []byte) {
	t.Helper()
	kind, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil || kind != "multipart/mixed" {
		t.Fatal(kind, err)
	}
	parts := multipart.NewReader(msg.Body, params["boundary"])
	text, err := parts.NextPart()
	if err != nil {
		t.Fatal(err)
	}
	plain, err := io.ReadAll(text)
	lines := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(body)
	if err != nil || string(plain) != strings.ReplaceAll(lines, "\n", "\r\n") {
		t.Fatalf("decoded %q from %q: %v", plain, body, err)
	}
	file, err := parts.NextPart()
	if err != nil || file.FileName() != "receipt.bin" || file.Header.Get("Content-Transfer-Encoding") != "base64" {
		t.Fatalf("attachment: %v", err)
	}
	got, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, file))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("attachment changed: %v", err)
	}
	if _, err := parts.NextPart(); err != io.EOF {
		t.Fatalf("trailing part: %v", err)
	}

}

func TestMIMEDelivery(t *testing.T) {
	ctx, db := t.Context(), database(t)
	body, data := "Your order\n茶", bytes.Repeat([]byte{0, 255}, 60)
	wire, err := receiptMessage(body, data).Encode(time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	for _, fresh := range []bool{true, false} {
		if got, err := Receive(ctx, db, wire); err != nil || got != fresh {
			t.Fatal(got, err)
		}
	}
	calls := 0
	handle := func(_ context.Context, _ pgx.Tx, msg *mail.Message) error {
		calls++
		checkReceipt(t, msg, body, data)
		return nil
	}
	for _, want := range []bool{true, false} {
		if worked, err := (Router{}).ProcessOne(ctx, db, handle); err != nil || worked != want {
			t.Fatal(worked, err)
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}
