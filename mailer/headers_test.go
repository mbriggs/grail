package mailer

import (
	"bytes"
	"net/mail"
	"strings"
	"testing"
	"time"
)

func TestMessageHeaders(t *testing.T) {
	m := example()
	m.Bcc = []mail.Address{{Address: "archive@example.org"}}
	m.Headers = []Header{
		{Name: "List-Unsubscribe", Value: "<https://shop.example.org/stop/42>"},
		{Name: "List-Unsubscribe-Post", Value: "List-Unsubscribe=One-Click"},
		{Name: "X-Shop-Ref", Value: "order 42"},
		{Name: "X-Limit", Value: strings.Repeat("a", 989)},
	}
	data, err := m.Encode(time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	if captureErr := m.CheckCapture(); captureErr != nil {
		t.Fatal(captureErr)
	}
	parsed, err := mail.ReadMessage(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range m.Headers {
		if got := parsed.Header.Get(field.Name); got != field.Value {
			t.Fatalf("header %q = %q", field.Name, got)
		}
	}
	if bytes.Contains(data, []byte("archive@example.org")) || len(parsed.Header["Bcc"]) != 0 {
		t.Fatal("Bcc on wire")
	}
	for _, name := range []string{"", "-", "-Name", "Name-", "X:Leak", "X-Fold\r\nExtra", "X-Señor", "X-Space ", "X_Head", "Bcc", "bCc", "subject", "To", "From", "CC", "Sender", "Return-Path", "Resent-To", "Message-ID", "MIME-Version", "content-type", "Content-Transfer-Encoding", "References", "Auto-Submitted", "Reply-To", "Authentication-Results", "DKIM-Signature", "Date", "Received"} {
		rejectHeader(t, []Header{{Name: name, Value: "private"}})
	}
	for _, value := range []string{"", " invalid", "invalid ", "private\nCc: admin@example.org", "private\rbcc", "private\x00", "private\t", "private\x7f", "privaté", strings.Repeat("p", 990)} {
		rejectHeader(t, []Header{{Name: "X-Limit", Value: value}})
	}
	rejectHeader(t, []Header{{Name: "X-Key", Value: "private"}, {Name: "x-key", Value: "secret"}})
}

func rejectHeader(t *testing.T, headers []Header) {
	t.Helper()
	m := example()
	m.Headers = headers
	data, err := m.Encode(time.Now())
	if data != nil || err == nil || strings.Contains(err.Error(), "private") {
		t.Fatalf("encoded bad headers %q: %v", headers, err)
	}
	if err := m.CheckCapture(); err == nil || strings.Contains(err.Error(), "private") {
		t.Fatalf("captured bad headers %q: %v", headers, err)
	}
}
