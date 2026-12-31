package mailbox

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"mime/multipart"
	"net/mail"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testcases"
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
		incoming, err := mail.ReadMessage(bytes.NewReader(wire))
		if err != nil {
			t.Fatal(err)
		}
		parts, err := (MIME{MaxBytes: len(wire), MaxBodyBytes: int64(len(wire))}).Decode(incoming)
		if err != nil || len(parts) != 2 || parts[1].Name != "receipt.bin" || !bytes.Equal(parts[1].Data, data) {
			t.Fatal("incoming MIME round trip", err)
		}

		msg.Header["Content-Type"] = append(msg.Header["Content-Type"], string(data))
		if validContentType(msg.Header) {
			t.Fatal("duplicate MIME declaration accepted")
		}
	})
}

// Exercise the encoder and the receiving application together. Parameter
// decoding must preserve names even when the payload looks like MIME.
func FuzzAttachment(f *testing.F) {
	for _, name := range []string{`Tea "large" + 50%.bin`, `茶 "50%" +.csv`, "=?UTF-8?B?VGVh?=", "a;b.txt", "a%20b", "a\\b", "a/b", "", ".", "..", "x\r\nHeader: value"} {
		f.Add(name, []byte{0, 255, 13, 10})
	}
	f.Fuzz(func(t *testing.T, name string, data []byte) {
		if len(data) > ticketLimit || len(name) > 1024 {
			return
		}
		m := receiptMessage("", data)
		m.Attachments[0].Name = name
		raw, err := m.Encode(time.Unix(0, 0))
		invalid := name == "" || name == "." || name == ".." || !utf8.ValidString(name) || strings.ContainsAny(name, `/\`) || strings.ContainsFunc(name, func(r rune) bool { return r < 32 || r == 127 })
		if invalid {
			if err == nil {
				t.Fatal("accepted invalid attachment name")
			}
			return
		}
		if err != nil {
			// Even fully escaped, 300 bytes fit the disposition header.
			if len(name) <= 300 {
				t.Fatal(name, err)
			}
			return
		}
		parts, err := readTicket(raw)
		if err != nil || len(parts) != 2 || parts[1].Name != name || !bytes.Equal(parts[1].Data, data) {
			t.Fatalf("attachment %q did not round trip: %v", name, err)
		}
	})
}

func receiptMessage(body string, data []byte) mailer.Message {
	return mailer.Message{ID: "order@shop.test", From: mail.Address{Address: "store@shop.test"}, To: []mail.Address{{Address: "ada@shop.test"}}, Subject: "Order", Body: body,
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

func ticketMessage(t testing.TB, html bool, files int) ([]byte, []Part) {
	t.Helper()
	msg := mailer.Message{From: mail.Address{Address: "ada@shop.test"}, To: []mail.Address{{Address: "tickets@example.org"}}, ID: "help@shop.test", Subject: "Delivery", Body: "Tea = 茶"}
	want := []Part{{"text/plain", "", "", []byte(msg.Body)}}
	if html {
		msg.HTML = "<b>Tea &amp; 茶</b>"
		want = append(want, Part{"text/html", "", "", []byte(msg.HTML)})
	}
	for i := range files {
		file := mailer.Attachment{Name: fmt.Sprintf("reçu-%d.bin", i), Type: "application/octet-stream", Data: bytes.Repeat([]byte{0, 255, 13, 10, byte(i)}, 18)}
		msg.Attachments = append(msg.Attachments, file)
		want = append(want, Part{file.Type, file.Name, "", file.Data})
	}
	raw, err := msg.Encode(time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	got, err := readTicket(raw)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded %v, want %v: %v", got, want, err)
	}
	return raw, got
}

func readTicket(raw []byte) ([]Part, error) {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	var parts []Part
	err = (MIME{MaxBytes: ticketLimit}).Walk(msg, func(p Part) error {
		parts = append(parts, p)
		return nil
	})
	return parts, err
}

func BenchmarkTicketDecode(b *testing.B) {
	wire, parts := ticketMessage(b, true, 4)
	b.ReportAllocs()
	b.SetBytes(int64(len(wire)))
	for b.Loop() {
		got, err := readTicket(wire)
		if err != nil || len(got) != len(parts) || !bytes.Equal(got[len(got)-1].Data, parts[len(parts)-1].Data) {
			b.Fatal("lost attachment", err)
		}
	}
}

func TestTicketBoundaries(t *testing.T) {
	for _, n := range []int{ticketLimit, ticketLimit + 1} {
		raw, err := receiptMessage("x", make([]byte, n-1)).Encode(time.Unix(0, 0))
		if err != nil {
			t.Fatal(err)
		}
		parts, err := readTicket(raw)
		if n == ticketLimit {
			if err != nil || len(parts) != 2 || len(parts[1].Data) != n-1 {
				t.Fatalf("at limit: %d %v", len(parts), err)
			}
		} else if !errtree.Exact(err, ErrBounce) || len(parts) != 1 {
			t.Fatalf("over limit: %d %v", len(parts), err)
		}
	}
	raw, _ := ticketMessage(t, true, 2)
	// Every cut in the last file or closing delimiter, up to the final
	// pair of dashes. A trailing CRLF is optional.
	first := bytes.LastIndex(raw, []byte("\r\n\r\n")) + 4
	for cut := first; cut < len(raw)-2; cut++ {
		parts, err := readTicket(raw[:cut])
		if !errtree.Exact(err, ErrBounce) || len(parts) < 3 {
			t.Fatalf("cut %d: %d staged, %v", cut, len(parts), err)
		}
	}
	for _, h := range []string{
		"Content-Disposition: attachment; filename*=utf-8''bad%00name",
		"Content-Transfer-Encoding: base64",
		"Content-Transfer-Encoding: binary-unknown",
		"Content-Type: multipart/alternative; boundary=missing",
		"Content-Type: text/plain\r\nContent-Type: text/html",
	} {
		if _, err := readTicket([]byte(h + "\r\n\r\n!")); !errtree.Exact(err, ErrBounce) {
			t.Errorf("%q: %v", h, err)
		}
	}
}

func TestRailsTicketParts(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	var sources [][]byte
	var want [][]Part
	for _, html := range []bool{false, true} {
		for _, files := range []int{0, 2} {
			raw, parts := ticketMessage(t, html, files)
			sources = append(sources, raw)
			want = append(want, parts)
		}
	}
	fixture, err := fs.ReadFile(os.DirFS(root), "actionmailbox/test/fixtures/files/invalid_utf.eml")
	if err != nil {
		t.Fatal(err)
	}
	// Rails' relay fixture omits the inner closing boundary. Retain our
	// strict bounce, then compare the same text with complete framing.
	if _, bounceErr := readTicket(fixture); !errtree.Exact(bounceErr, ErrBounce) {
		t.Fatal("missing boundary", bounceErr)
	}

	last := bytes.LastIndex(fixture, []byte("------=_NextPart_000"))
	if last < 0 {
		t.Fatal("fixture changed")
	}
	fixed := string(fixture[:last]) + "------=_NextPart_001_1690_01D8E494.BE7019A0--\n" + string(fixture[last:])
	complete := []byte(strings.ReplaceAll(fixed, "\n", "\r\n"))
	bodies, err := readTicket(complete)
	if err != nil || len(bodies) != 2 {
		t.Fatal(len(bodies), err)
	}
	// Ruby Mail recovers both bodies even from the original.
	sources = append(sources, complete, fixture)
	want = append(want, bodies, bodies)
	inline := deskMessage(t, 2)
	parts, err := readTicket(inline)
	if err != nil || len(parts) != 5 || parts[2].CID != "photo@shop.test" {
		t.Fatal(parts, err)
	}
	sources = append(sources, inline)
	want = append(want, parts)
	// Identical transfer encoding and charset, different disposition.
	mixed := []byte("Content-Type: multipart/mixed; boundary=split\r\n\r\n--split\r\n")
	mixed = append(mixed, ticketText("Shift_JIS", "base64", "koM=")...)
	mixed = append(mixed, "\r\n--split\r\nContent-Disposition: attachment; filename=tea.txt\r\n"...)
	mixed = append(mixed, ticketText("Shift_JIS", "base64", "koM=")...)
	mixed = append(mixed, "\r\n--split--\r\n"...)
	leaves, err := readTicket(mixed)
	if err != nil || len(leaves) != 2 || string(leaves[0].Data) != "茶" || !bytes.Equal(leaves[1].Data, []byte{0x92, 0x83}) {
		t.Fatal(leaves, err)
	}
	sources = append(sources, mixed)
	want = append(want, leaves)
	for _, tc := range ticketCharsets {
		raw := ticketText(tc.header, tc.encoding, tc.body)
		decoded := tc.want
		if decoded == "" {
			// Ruby Mail substitutes a replacement character. The desk bounces instead.
			decoded = "�"
		}
		sources = append(sources, raw)
		want = append(want, []Part{{Kind: "text/plain", Data: []byte(decoded)}})
	}
	in, err := json.Marshal(sources)
	if err != nil {
		t.Fatal(err)
	}
	cmd := testcases.Ruby(t.Context(), "-I"+root+"/actionmailbox/lib", "-I"+root+"/activesupport/lib", "testdata/tickets.rb")
	cmd.Stdin = bytes.NewReader(in)
	out, err := cmd.CombinedOutput()
	var got [][]Part
	if err != nil || json.Unmarshal(out, &got) != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%v: %s", err, out)
	}
}

// Encoded wire samples are independent of the Go decoders.
type ticketCharset struct{ header, encoding, body, want string }

var ticketCharsets = []ticketCharset{
	{"windows-1251", "quoted-printable", "=D7=E0=E9", "Чай"},
	{"Windows-1252", "quoted-printable", "=80", "€"},
	{"Shift_JIS", "base64", "koM=", "茶"},
	{"EUC-JP", "quoted-printable", "=C3=E3", "茶"},
	{"GBK", "quoted-printable", "=B2=E8", "茶"},
	{"Big5", "quoted-printable", "=AF=F9", "茶"},
	{"EUC-KR", "quoted-printable", "=C2=F7", "차"},
	{"windows-1250", "quoted-printable", "=9Elu=9D", "žluť"},
	{"iso-8859-15", "quoted-printable", "=A4", "€"},
	{"ISO-2022-JP", "base64", "GyRCQ2MbKEI=", "茶"},
	{"GB2312", "quoted-printable", "=B2=E8", "茶"},
	{"windows-1252", "quoted-printable", "=81", ""},
	{"shift_jis", "quoted-printable", "=82", ""},
	{"GBK", "quoted-printable", "=A1", ""},
	{"utf-8", "quoted-printable", "=EF=BF=BD", "�"},
}

func ticketText(header, encoding, body string) []byte {
	return []byte("Content-Type: text/plain; charset=" + header + "\r\nContent-Transfer-Encoding: " + encoding + "\r\n\r\n" + body)
}

// These layouts come from ordinary mail programs. One odd part mustn't lose the message.
func TestTicketFromMailPrograms(t *testing.T) {
	message := func(kind, file string) []byte {
		return []byte("Content-Type: " + kind + "; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nhi\r\n--b\r\n" +
			file + "\r\nContent-Transfer-Encoding: base64\r\n\r\nAQID\r\n--b--\r\n")
	}
	data := []byte{1, 2, 3}
	for _, tc := range []struct {
		name string
		raw  []byte
		file Part
	}{
		{"inline photo without an ID", message("multipart/mixed", "Content-Type: image/jpeg; name=IMG.jpg\r\nContent-Disposition: inline; filename=IMG.jpg"), Part{Kind: "image/jpeg", Name: "IMG.jpg", Data: data}},
		{"inline photo with an ID", message("multipart/mixed", "Content-Type: image/jpeg\r\nContent-Disposition: inline; filename=IMG.jpg\r\nContent-ID: <a@b>"), Part{Kind: "image/jpeg", Name: "IMG.jpg", CID: "a@b", Data: data}},
		{"picture without a disposition", message("multipart/related", "Content-Type: image/png; name=a.png\r\nContent-ID: <x@y>"), Part{Kind: "image/png", Name: "a.png", CID: "x@y", Data: data}},
		{"picture with a useless ID", message("multipart/mixed", "Content-Type: image/png; name=a.png\r\nContent-ID: <bad id>"), Part{Kind: "image/png", Name: "a.png", Data: data}},
		{"file without a name", message("multipart/mixed", "Content-Type: application/pdf\r\nContent-Disposition: attachment"), Part{Kind: "application/pdf", Name: "attachment", Data: data}},
		{"signed message", message("multipart/signed; micalg=sha-256", "Content-Type: application/pkcs7-signature; name=smime.p7s\r\nContent-Disposition: attachment; filename=smime.p7s"), Part{Kind: "application/pkcs7-signature", Name: "smime.p7s", Data: data}},
		{"text file", message("multipart/mixed", "Content-Type: text/plain\r\nContent-Disposition: attachment"), Part{Kind: "text/plain", Name: "attachment", Data: data}},
		{"text named by its type", message("multipart/mixed", "Content-Type: text/plain; name=report.txt"), Part{Kind: "text/plain", Name: "report.txt", Data: data}},
		{"digest", []byte("Content-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\n\r\nhi\r\n--b\r\nContent-Type: multipart/digest; boundary=d\r\n\r\n--d\r\n\r\nSubject: old\r\n\r\nText\r\n--d--\r\n--b--\r\n"),
			Part{Kind: "message/rfc822", Name: "attachment", Data: []byte("Subject: old\r\n\r\nText")}},
	} {
		got, err := readTicket(tc.raw)
		want := []Part{{Kind: "text/plain", Data: []byte("hi")}, tc.file}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v, %v", tc.name, got, err)
		}
	}
}

// The text of an attached message isn't what the sender wrote now.
func TestTicketWithAttachedMessage(t *testing.T) {
	for _, mode := range []string{"attachment", "x-conversation"} {
		ticketWithAttachedMessage(t, mode)
	}
}

func ticketWithAttachedMessage(t *testing.T, mode string) {
	t.Helper()
	got, err := readTicket([]byte("Content-Type: multipart/mixed; boundary=a\r\n\r\n--a\r\nContent-Type: text/plain\r\n\r\nSee below\r\n" +
		"--a\r\nContent-Type: multipart/alternative; boundary=b\r\nContent-Disposition: " + mode + "; filename=conversation\r\n\r\n" +
		"--b\r\nContent-Type: text/plain\r\n\r\nPay me\r\n--b\r\nContent-Type: text/html; name=old.html\r\n\r\n<p>Pay me</p>\r\n--b--\r\n" +
		"--a\r\nContent-Type: text/plain\r\n\r\nBye\r\n--a--\r\n"))
	want := []Part{{Kind: "text/plain", Data: []byte("See below")}, {Kind: "text/plain", Name: "conversation", Data: []byte("Pay me")},
		{Kind: "text/html", Name: "old.html", Data: []byte("<p>Pay me</p>")}, {Kind: "text/plain", Data: []byte("Bye")}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v", got, err)
	}
}

// An attached message has content IDs of its own, which can repeat those of this one.
func TestTicketWithAttachedPictures(t *testing.T) {
	picture := func(boundary string) string {
		return "--" + boundary + "\r\nContent-Type: image/png; name=a.png\r\nContent-Disposition: inline\r\nContent-ID: <a@b>\r\n\r\nx\r\n--" + boundary + "--\r\n"
	}
	got, err := readTicket([]byte("Content-Type: multipart/mixed; boundary=a\r\n\r\n--a\r\nContent-Type: multipart/related; boundary=b\r\nContent-Disposition: attachment\r\n\r\n" +
		picture("b") + "--a\r\nContent-Type: multipart/related; boundary=c\r\n\r\n" + picture("c") + "--a--\r\n"))
	want := []Part{{Kind: "image/png", Name: "a.png", Data: []byte("x")}, {Kind: "image/png", Name: "a.png", CID: "a@b", Data: []byte("x")}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestTicketCharset(t *testing.T) {
	cases := []ticketCharset{
		{"iso-8859-2", "quoted-printable", "V=E1=BEen=FD", "Vážený"},
		{"ISO-8859-1", "quoted-printable", "caf=E9", "café"},
		{"iso-8859-2", "8bit", strings.Repeat("\xbe", ticketLimit/2), strings.Repeat("ž", ticketLimit/2)},
		{"iso-8859-2", "8bit", strings.Repeat("\xbe", ticketLimit/2) + "!", ""},
		{"utf-8", "quoted-printable", "=FF", ""},
		{"us-ascii", "quoted-printable", "=C3=A9", ""},
		{"unknown", "quoted-printable", "hi", ""},
		{"windows-1252", "8bit", strings.Repeat("\x80", ticketLimit/3) + "!", strings.Repeat("€", ticketLimit/3) + "!"},
		{"windows-1252", "8bit", strings.Repeat("\x80", ticketLimit/3) + "!!", ""},
	}
	for _, tc := range append(cases, ticketCharsets...) {
		parts, err := readTicket(ticketText(tc.header, tc.encoding, tc.body))
		if tc.want == "" {
			if !errtree.Exact(err, ErrBounce) || len(parts) != 0 {
				t.Errorf("accepted %s body (%d bytes)", tc.header, len(tc.body))
			}
		} else if err != nil || len(parts) != 1 || string(parts[0].Data) != tc.want {
			t.Errorf("wrong %s text (%d bytes): %v", tc.header, len(tc.body), err)
		}
	}
}

func relatedMessage(t *testing.T, label string, extra ...mailer.Attachment) []byte {
	t.Helper()
	image := mailer.Inline("photo.png", "image/png", []byte(label))
	image.ContentID = "photo@shop.test"
	msg := mailer.Message{From: mail.Address{Address: "ada@shop.test"}, To: []mail.Address{{Address: "tickets@example.org"}}, ID: "reply@shop.test", Subject: "Help", Body: "Photo", HTML: `<img src="cid:photo@shop.test">`, Attachments: append([]mailer.Attachment{image}, extra...)}
	raw, err := msg.Encode(time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// These synthetic messages isolate common serialization conventions. They
// contain no personal mail or identifying routing headers.
func TestMailClientFormats(t *testing.T) {
	testcases.Corpus(t, "testdata/mua/*.eml", 64<<10, func(t *testing.T, wire []byte) {
		msg, err := mail.ReadMessage(bytes.NewReader(wire))
		if err != nil {
			t.Fatal(err)
		}
		parts, err := (MIME{MaxBytes: 1024}).Decode(msg)
		if err != nil || len(parts) == 0 {
			t.Fatal(parts, err)
		}
		want := "Tea"
		if strings.HasSuffix(t.Name(), "/outlook.eml") {
			want = "Tea – coffee"
		}
		if strings.TrimSpace(string(parts[0].Data)) != want {
			t.Errorf("body %q", parts[0].Data)
		}
		if strings.HasSuffix(t.Name(), "/apple.eml") && (len(parts) != 2 || parts[1].Name != "tea menu.bin" || !bytes.Equal(parts[1].Data, []byte{1, 2, 3})) {
			t.Errorf("attachment: %+v", parts)
		}
		if strings.HasSuffix(t.Name(), "/gmail.eml") && (len(parts) != 2 || string(parts[1].Data) != "<p>Tea</p>") {
			t.Errorf("alternative: %+v", parts)
		}
	})
}

func TestUnnamedBinaryPart(t *testing.T) {
	msg, err := mail.ReadMessage(strings.NewReader("Content-Type: application/octet-stream\r\n\r\nbytes"))
	if err != nil {
		t.Fatal(err)
	}
	parts, err := (MIME{}).Decode(msg)
	if err != nil || len(parts) != 1 || parts[0].Name != "attachment" || string(parts[0].Data) != "bytes" {
		t.Fatalf("got %+v, %v", parts, err)
	}
}
