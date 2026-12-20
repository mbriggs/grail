package mailer

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"testing"
	"time"
)

func example() Message {
	return Message{To: []mail.Address{{Address: "ada@example.org"}}, Subject: "Café 茶", Body: "First\n" + strings.Repeat("茶 ", 100), From: mail.Address{Address: "alerts@example.org"}, ID: "restock-23@example.org"}
}

type headerSink int

func (remaining *headerSink) Write(b []byte) (int, error) {
	if *remaining == 0 {
		return 0, io.ErrClosedPipe
	}
	*remaining--
	return len(b), nil
}

func TestPartWriteFailure(t *testing.T) {
	// Content-Type, Content-Transfer-Encoding, then the header separator.
	for n := range 3 {
		dst := headerSink(n)
		body, err := part(&dst, nil, "text/plain", "quoted-printable")
		if body != nil || !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("after %d writes, body %v error %v", n, body, err)
		}
	}
}

// Inspect decoded parts, independent of random MIME boundaries.
func TestMessage(t *testing.T) {
	for _, variant := range []string{"plain", "alternative", "file", "both"} {
		t.Run(variant, func(t *testing.T) {
			l := example()
			if variant == "alternative" || variant == "both" {
				l.HTML = "<p>Tea &amp; cake</p>"
			}
			if variant == "file" || variant == "both" {
				l.Attachments = []Attachment{
					{Name: "stock.bin", Type: "application/octet-stream", Data: bytes.Repeat([]byte{0, 1, 2, 255}, 128)},
					{Name: "empty.bin", Type: "application/octet-stream", Data: nil},
					{Name: "résumé + 茶.csv", Type: "text/csv", Data: []byte("Tea,3\r\n")},
					{Name: "=?UTF-8?B?VGVh?=", Type: "text/plain", Data: []byte("literal filename")},
				}
			}
			at := time.Unix(0, 0).UTC()
			wire, err := l.Encode(at)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.ContainsAny(bytes.ReplaceAll(wire, []byte("\r\n"), nil), "\r\n") {
				t.Fatal("bare newline")
			}
			msg, err := mail.ReadMessage(bytes.NewReader(wire))
			if err != nil {
				t.Fatal(err)
			}
			when, err := msg.Header.Date()
			if err != nil || !when.Equal(at) {
				t.Fatal(when, err)
			}
			subject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
			if err != nil || subject != l.Subject || msg.Header.Get("Message-ID") != "<"+l.ID+">" || msg.Header.Get("To") != l.To[0].Address || msg.Header.Get("From") != l.From.Address {
				t.Fatal(msg.Header, err)
			}
			body := readPart(t, msg.Header.Get("Content-Type"), msg.Header.Get("Content-Transfer-Encoding"), msg.Body)
			if len(l.Attachments) > 0 {
				if body.kind != "multipart/mixed" || len(body.parts) != 1+len(l.Attachments) {
					t.Fatal(body)
				}
				for i, f := range l.Attachments {
					part := body.parts[i+1]
					if part.kind != f.Type || part.filename != f.Name || !bytes.Equal(part.data, f.Data) {
						t.Fatal(part)
					}
				}
				body = body.parts[0]
			}
			if l.HTML != "" {
				if body.kind != "multipart/alternative" || len(body.parts) != 2 || body.parts[1].kind != "text/html" || string(body.parts[1].data) != string(l.HTML) {
					t.Fatal(body)
				}
				body = body.parts[0]
			}
			if body.kind != "text/plain" || string(body.data) != strings.ReplaceAll(l.Body, "\n", "\r\n") {
				t.Fatal(body)
			}
		})
	}
}

func TestLongRecipientLink(t *testing.T) {
	const domain = "@example.org"
	address := strings.Repeat("a", 980-len(domain)) + domain
	m := example()
	m.To[0].Address = address
	m.Body = "https://example.org/join?verification_token=" + strings.Repeat("xY-9_", 350) + "=="
	wire, err := m.Encode(time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	msg, err := mail.ReadMessage(bytes.NewReader(wire))
	if err != nil {
		t.Fatal(err)
	}
	body := readPart(t, msg.Header.Get("Content-Type"), msg.Header.Get("Content-Transfer-Encoding"), msg.Body)
	if msg.Header.Get("To") != address || string(body.data) != m.Body {
		t.Fatal("recipient or link changed in transit")
	}
	m.To[0].Address = "x" + address
	if _, err := m.Encode(time.Unix(0, 0)); err == nil {
		t.Fatal("accepted recipient beyond the header budget")
	}
}

func TestEncodedLineBreaks(t *testing.T) {
	m := example()
	m.Body = "first\r茶\nlast"
	m.HTML = "<p>\r=\n</p>"
	wire, err := m.Encode(time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	msg, err := mail.ReadMessage(bytes.NewReader(wire))
	if err != nil {
		t.Fatal(err)
	}
	body := readPart(t, msg.Header.Get("Content-Type"), "", msg.Body)
	if len(body.parts) != 2 || string(body.parts[0].data) != "first\r\n茶\r\nlast" || string(body.parts[1].data) != "<p>\r\n=\r\n</p>" {
		t.Fatalf("decoded parts: %+v", body.parts)
	}
}

type decoded struct {
	id, disposition string
	params          map[string]string
	kind, filename  string
	data            []byte
	parts           []decoded
}

func readPart(t *testing.T, contentType, encoding string, r io.Reader) decoded {
	t.Helper()
	kind, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		t.Fatal(err)
	}
	result := decoded{kind: kind, params: params}
	if strings.HasPrefix(kind, "multipart/") {
		parts := multipart.NewReader(r, params["boundary"])
		for {
			p, nextRawPartErr := parts.NextRawPart()
			if nextRawPartErr == io.EOF {
				break
			}
			if nextRawPartErr != nil {
				t.Fatal(nextRawPartErr)
			}
			child := readPart(t, p.Header.Get("Content-Type"), p.Header.Get("Content-Transfer-Encoding"), p)
			child.filename = p.FileName()
			child.id = p.Header.Get("Content-ID")
			if raw := p.Header.Get("Content-Disposition"); raw != "" {
				var parseErr error
				child.disposition, _, parseErr = mime.ParseMediaType(raw)
				if parseErr != nil {
					t.Fatal(parseErr)
				}
			}
			result.parts = append(result.parts, child)
		}
		return result
	}
	switch encoding {
	case "quoted-printable":
		r = quotedprintable.NewReader(r)
	case "base64":
		raw, readAllErr := io.ReadAll(r)
		if readAllErr != nil {
			t.Fatal(readAllErr)
		}
		for _, line := range bytes.Split(raw, []byte("\r\n")) {
			if len(line) > 76 {
				t.Fatal("long base64 line")
			}
		}
		r = base64.NewDecoder(base64.StdEncoding, bytes.NewReader(raw))
	default:
		t.Fatal(encoding)
	}
	result.data, err = io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestInvalidHeaders(t *testing.T) {
	const extra = "\r\nBcc: other@example.org"
	for _, change := range []func(*Message){
		func(l *Message) { l.Body += "\xff" },
		func(l *Message) { l.HTML += "\xff" },
		func(l *Message) { l.Subject += extra },
		func(l *Message) { l.To[0].Address += extra },
		func(l *Message) { l.From.Address += extra },
		func(l *Message) { l.From.Name = extra },
		func(l *Message) { l.From.Name = strings.Repeat("a", 981) },
		func(l *Message) { l.ID = "reset-42@équipe.example" },
		func(l *Message) { l.To[0].Name = "\xff" },
		func(l *Message) { l.ReplyTo.Address = "a@example.org" + extra },
		func(l *Message) { l.ReplyTo.Name = "No address" },
		func(l *Message) { l.ReplyTo.Address = "a@example.org"; l.ReplyTo.Name = extra },
		func(l *Message) { l.To[0].Name = strings.Repeat("茶", 300) },
		func(l *Message) { l.ID += "> <new@example.org" },
		func(l *Message) { l.To[0].Address = "a@example.org, b@example.org" },
		func(l *Message) { l.Subject = strings.Repeat("s", 1000) },
		func(l *Message) { l.Attachments[0].Name = "../secret" },
		func(l *Message) { l.Attachments[0].Name += extra },
		func(l *Message) { l.Attachments[0].Type += extra },
		func(l *Message) { l.Attachments[0].Type = "multipart/mixed" },
		func(l *Message) { l.Attachments[0].Name = strings.Repeat("a", 1000) },
	} {
		l := example()
		l.Attachments = []Attachment{{Name: "note.txt", Type: "text/plain"}}
		change(&l)
		if data, err := l.Encode(time.Now()); err == nil || data != nil {
			t.Errorf("accepted %+v", l)
		}
	}
}

func FuzzSubject(f *testing.F) {
	for _, subject := range []string{
		"Tea", "Café 茶", " =?UTF-8?Q?Tea?= ", "=?UTF-8?B?VGVh?= is back in stock",
		strings.Repeat("a", 44) + "=?UTF-8?Q?Tea?=", " x ", "a\r\nb", strings.Repeat("茶", 326), strings.Repeat("=?", 490),
	} {
		f.Add(subject)
	}
	f.Fuzz(func(t *testing.T, subject string) {
		l := example()
		l.Subject = subject
		wire, err := l.Encode(time.Unix(0, 0))
		if err != nil {
			if len(subject) <= 980 && printable(subject) {
				t.Fatalf("printable subject rejected: %v", err)
			}
			return
		}
		headers, _, _ := bytes.Cut(wire, []byte("\r\n\r\n"))
		for line := range bytes.SplitSeq(headers, []byte("\r\n")) {
			if len(line) > 998 {
				t.Fatalf("header line of %d bytes", len(line))
			}
		}
		msg, err := mail.ReadMessage(bytes.NewReader(wire))
		if err != nil {
			t.Fatal(err)
		}
		got, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
		if err != nil || got != subject {
			t.Fatalf("decoded %q instead of %q: %v", got, subject, err)
		}
	})
}

func TestAddresses(t *testing.T) {
	m := example()
	m.From.Name = "Tea, Inc."
	m.To[0].Name = "Renée"
	m.ReplyTo.Address = "returns@example.org"
	m.ReplyTo.Name = "Returns"
	wire, err := m.Encode(time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	msg, err := mail.ReadMessage(bytes.NewReader(wire))
	if err != nil {
		t.Fatal(err)
	}
	for header, want := range map[string]mail.Address{
		"From":     {Name: m.From.Name, Address: m.From.Address},
		"To":       {Name: m.To[0].Name, Address: m.To[0].Address},
		"Reply-To": {Name: m.ReplyTo.Name, Address: m.ReplyTo.Address},
	} {
		got, err := msg.Header.AddressList(header)
		if err != nil || len(got) != 1 || *got[0] != want {
			t.Errorf("%s: %v, %v", header, got, err)
		}
	}
}

func BenchmarkEncode(b *testing.B) {
	for _, kind := range []string{"plain", "rich", "quoted"} {
		b.Run(kind, func(b *testing.B) {
			m := example()
			if kind != "plain" {
				m.HTML = "<p>Tea</p>"
				m.Attachments = []Attachment{{Name: "stock.bin", Type: "application/octet-stream", Data: make([]byte, 65536)}}
			}
			if kind == "quoted" {
				m.Attachments[0].Name = `Tea "large" + 50%.bin`
			}
			b.ReportAllocs()
			at := time.Unix(0, 0)
			for b.Loop() {
				if _, err := m.Encode(at); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestAttachmentHeaders(t *testing.T) {
	for _, tc := range []struct{ id, name, kind string }{
		{"茶@example.org", "file", "text/plain"},
		{"id@例.org", "file", "text/plain"},
		{"id@example.org", ".", "image/png"},
		{"id@example.org", "..", "image/png"},
		{"id@example.org", "mail.eml", "message/rfc822"},
		{"id@example.org", "report", "Message/delivery-status"},
		{"id@example.org", "file", "text/plain; name=other"},
		{"id@example.org", "file", "text/plain; filename=other"},
		{"id@example.org", "file", "text/plain; charset=\"a\x00b\""},
		{"id@example.org", "file", "text/plain; charset=utf-8\r\n"},
	} {
		m := example()
		m.ID = tc.id
		m.Attachments = []Attachment{{Name: tc.name, Type: tc.kind}}
		if wire, err := m.Encode(time.Time{}); err == nil || wire != nil {
			t.Errorf("accepted %q", tc)
		}
	}
}

func TestCalendarAttachment(t *testing.T) {
	m := example()
	a := Attachment{Name: `meeting "茶".ics`, Type: `text/calendar; method=REQUEST; charset="UTF-8"`, Data: []byte("BEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n")}
	m.Attachments = []Attachment{a}
	wire, err := m.Encode(time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	msg, err := mail.ReadMessage(bytes.NewReader(wire))
	if err != nil {
		t.Fatal(err)
	}
	body := readPart(t, msg.Header.Get("Content-Type"), "", msg.Body)
	if len(body.parts) != 2 {
		t.Fatal(body)
	}
	file := body.parts[1]
	if file.kind != "text/calendar" || file.params["method"] != "REQUEST" || file.params["charset"] != "UTF-8" || file.filename != a.Name || !bytes.Equal(file.data, a.Data) {
		t.Fatal(file)
	}
}

func TestHTMLBody(t *testing.T) {
	for _, kind := range []string{"single", "mixed", "related"} {
		m := example()
		m.Body = ""
		m.HTML = "<b>Tea &amp; cake</b>"
		switch kind {
		case "mixed":
			m.Attachments = []Attachment{{Name: "notes.txt", Type: "text/plain", Data: []byte("tea")}}
		case "related":
			m.Attachments = []Attachment{Inline("badge.png", "image/png", []byte{1})}
		}
		wire, err := m.Encode(time.Unix(0, 0))
		if err != nil {
			t.Fatal(err)
		}
		msg, err := mail.ReadMessage(bytes.NewReader(wire))
		if err != nil {
			t.Fatal(err)
		}
		body := readPart(t, msg.Header.Get("Content-Type"), msg.Header.Get("Content-Transfer-Encoding"), msg.Body)
		if kind != "single" {
			if body.kind != "multipart/"+kind || len(body.parts) != 2 {
				t.Fatal(body)
			}
			body = body.parts[0]
		}
		if body.kind != "text/html" || string(body.data) != string(m.HTML) {
			t.Fatal(kind, body.kind)
		}
	}
}

func TestHTTPSOrigin(t *testing.T) {
	for _, base := range []string{"https://example.org", "https://example.org:8443", "https://[::1]:443"} {
		for _, suffix := range []string{"", "/"} {
			if got, err := HTTPSOrigin(base + suffix); err != nil || got != base {
				t.Fatalf("origin %q: %q, %v", base+suffix, got, err)
			}
		}
	}
	for _, raw := range []string{"", "http://example.org", "https://", "https://:443", "https://example.org:", "https://example.org:0", "https://example.org:65536", "https://example.org:bad", "https://me:secret@example.org", "https://example.org/path", "https://example.org//", "https://example.org?", "https://example.org/#"} {
		if base, err := HTTPSOrigin(raw); base != "" || err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("origin %q: %q, %v", raw, base, err)
		}
	}
}

func TestParseSender(t *testing.T) {
	for raw, name := range map[string]string{
		"team@example.org":                   "",
		"Équipe <team@example.org>":          "Équipe",
		`"Support, Team" <team@example.org>`: "Support, Team",
	} {
		sender, err := ParseSender(raw)
		from, domain := sender.from, sender.Domain()
		if err != nil || from.Name != name || from.Address != "team@example.org" || domain != "example.org" {
			t.Fatalf("%q: %v, %q, %v", raw, from, domain, err)
		}
		msg := sender.Message("reset-42", "ada@example.org", "Reset password")
		if msg.From != from || msg.ID != "reset-42@example.org" || msg.Subject != "Reset password" || len(msg.To) != 1 || msg.To[0] != (mail.Address{Address: "ada@example.org"}) {
			t.Fatal(msg)
		}
		msg.Body = "Hello"
		if _, err := msg.Encode(time.Unix(0, 0)); err != nil {
			t.Fatal(err)
		}
	}
	for _, raw := range []string{"", "invalid", "a@example.org,b@example.org", "team@équipe.example",
		"Team\r\n <team@example.org>", strings.Repeat("a", 981) + " <team@example.org>"} {
		sender, err := ParseSender(raw)
		if err == nil || sender != (Sender{}) {
			t.Errorf("accepted invalid sender %q", raw)
		}
	}
}
