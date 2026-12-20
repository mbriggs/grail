package mailbox

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"mime/multipart"
	"net/http/httptest"
	"net/mail"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/record"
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
		incoming, err := mail.ReadMessage(bytes.NewReader(wire))
		if err != nil {
			t.Fatal(err)
		}
		parts, err := (MIME{MaxBytes: len(wire), MaxBodyBytes: int64(len(wire))}).Decode(incoming)
		if err != nil || len(parts) != 2 || parts[1].Name != "receipt.bin" || !bytes.Equal(parts[1].Data, data) {
			t.Fatal("incoming MIME round trip", err)
		}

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

func TestTicketDelivery(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), database(t)
	if _, err := db.Exec(ctx, ticketSchema); err != nil {
		t.Fatal(err)
	}
	relay := Relay{DB: db, Password: "secret", MaxBytes: 1 << 20}
	post := func(raw []byte) {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), "POST", "https://shop.test/inbound", bytes.NewReader(raw))
		r.SetBasicAuth("actionmailbox", relay.Password)
		r.Header.Set("Content-Type", "message/rfc822")
		w := httptest.NewRecorder()
		relay.ServeHTTP(w, r)
		if w.Code != 204 {
			t.Fatal(w.Code)
		}
	}
	check := func(raw []byte, status string, tickets, parts int) {
		t.Helper()
		var got string
		var n, p int
		err := db.QueryRow(ctx, `SELECT status,(SELECT count(*) FROM tickets),(SELECT count(*) FROM ticket_parts)
  FROM grail_mailbox.inbound_emails WHERE source=$1`, raw).Scan(&got, &n, &p)
		if err != nil || got != status || n != tickets || p != parts {
			t.Fatalf("want %s %d/%d, got %s %d/%d: %v", status, tickets, parts, got, n, p, err)
		}
	}
	router := Router{Attempts: 2, Wait: job.Fixed(0, 0)}
	wire, want := ticketMessage(t, true, 4)
	truncated := wire[:bytes.LastIndex(wire, []byte("\r\n--"))]

	msg := receiptMessage("too many", nil)
	msg.To[0].Address = "tickets@example.org"
	msg.Attachments = slices.Repeat(msg.Attachments, 7)
	many, err := msg.Encode(time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	badName := []byte("To: tickets@example.org\r\nContent-Disposition: attachment; filename*=utf-8''bad%00name\r\n\r\ncontent")
	inline := relatedMessage(t, "photo")
	gmail := bytes.ReplaceAll(inline, []byte("photo@shop.test"), []byte("ii_abc123"))
	if gmailParts, gmailErr := readTicket(gmail); gmailErr != nil || len(gmailParts) == 0 || gmailParts[len(gmailParts)-1].CID != "ii_abc123" {
		t.Fatal(gmailParts, gmailErr)
	}
	badID := bytes.Replace(inline, []byte("<photo@shop.test>"), []byte("<bad id>"), 1)
	duplicateHeader := bytes.Replace(inline, []byte("<photo@shop.test>"), []byte("<photo@shop.test>\r\nContent-ID: <photo@shop.test>"), 1)
	unrelated := bytes.Replace(inline, []byte("multipart/related"), []byte("multipart/mixed"), 1)
	two := relatedMessage(t, "first", mailer.Attachment{Name: "second.png", Type: "image/png", Data: []byte("second"), ContentID: "other@shop.test"})
	duplicatePart := bytes.Replace(two, []byte("<other@shop.test>"), []byte("<photo@shop.test>"), 1)
	// Fail the second body after the first has already been stored.
	badText := bytes.Replace(deskMessage(t, 2), []byte("=92=83"), []byte("=82=20"), 1)
	rejected := [][]byte{truncated, many, badName, badID, duplicateHeader, unrelated, duplicatePart, badText}
	for _, bad := range rejected {
		post(bad)
		if worked, processOneErr := router.ProcessOne(ctx, db, routeMessage); !worked || processOneErr != nil {
			t.Fatal(worked, processOneErr)
		}
		check(bad, "bounced", 0, 0)
	}
	post(wire)
	checkParts := func(q record.DB) {
		t.Helper()
		rows, queryErr := q.Query(ctx, "SELECT kind,filename AS name,cid,data FROM ticket_parts ORDER BY position")
		if queryErr != nil {
			t.Fatal(queryErr)
		}
		got, queryErr := pgx.CollectRows(rows, pgx.RowToStructByName[Part])
		if queryErr != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("ticket parts: %v %v", got, queryErr)
		}
	}
	abort := errors.New("interrupt after attachment insert")
	worked, err := router.ProcessOne(ctx, db, func(ctx context.Context, tx pgx.Tx, msg *mail.Message) error {
		if routeMessageErr := routeMessage(ctx, tx, msg); routeMessageErr != nil {
			return routeMessageErr
		}
		checkParts(tx)
		return abort
	})
	if !worked || !errors.Is(err, abort) {
		t.Fatal(worked, err)
	}
	check(wire, "pending", 0, 0)
	post(wire)
	if worked, err := router.ProcessOne(ctx, db, routeMessage); !worked || err != nil {
		t.Fatal(worked, err)
	}
	check(wire, "delivered", 1, len(want))
	post(wire)
	if worked, err := router.ProcessOne(ctx, db, routeMessage); worked || err != nil {
		t.Fatal(worked, err)
	}
	// A delivered ticket owns its files even after receipt retention expires.
	if n, err := Purge(ctx, db, time.Now().Add(time.Hour)); err != nil || n != int64(len(rejected))+1 {
		t.Fatal(n, err)
	}
	checkParts(db)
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
	{"windows-1252", "quoted-printable", "=81", ""},
	{"shift_jis", "quoted-printable", "=82", ""},
	{"GBK", "quoted-printable", "=A1", ""},
	{"utf-8", "quoted-printable", "=EF=BF=BD", "�"},
}

func ticketText(header, encoding, body string) []byte {
	return []byte("Content-Type: text/plain; charset=" + header + "\r\nContent-Transfer-Encoding: " + encoding + "\r\n\r\n" + body)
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

func TestTicketImages(t *testing.T) {
	t.Parallel()
	db, ids := assignedTickets(t)
	for i, ticket := range ids {
		parts, err := readTicket(deskMessage(t, i+1))
		if err != nil || len(parts) != 5 {
			t.Fatal(len(parts), err)
		}
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		req.SetPathValue("ticket", fmt.Sprint(ticket))
		w := httptest.NewRecorder()
		ticketDesk(t, db, int64(i+1))(w, req)
		want := fmt.Sprintf(`<!doctype html><meta charset=utf-8><main>Tea &amp; 茶 &lt;img src=/track&gt;<br><img src="/tickets/%d/images/photo@shop.test" alt=""></main>`, ticket)
		if w.Code != 200 || w.Body.String() != want {
			t.Fatalf("ticket page %d: %s", w.Code, w.Body.String())
		}
		for _, ref := range []string{"cid:photo@shop.test", "cid:", "cid:download@shop.test", "cid:missing@shop.test", "https://shop.test/photo"} {
			for agent := range int64(4) {
				got, err := ticketImage(t.Context(), db, agent, ticket, ref)
				if agent == int64(i+1) && ref == "cid:photo@shop.test" {
					if err != nil || !bytes.Equal(got, parts[2].Data) {
						t.Fatal("wrong image", err)
					}
				} else if !errors.Is(err, pgx.ErrNoRows) {
					t.Fatal(agent, ticket, ref, err)
				}
			}
		}
	}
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
	if _, err = (MIME{}).Decode(msg); !errors.Is(err, ErrBounce) {
		t.Fatalf("expected bounce for unnamed attachment: %v", err)
	}
}
