// Package mailer composes MIME messages and delivers them to files or SMTP.
package mailer

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Message carries text or HTML or both, and ordered attachments.
// Only Destinations includes Bcc on delivery.
// An empty Body with nonempty HTML sends only HTML. Addresses are bare.
// Encode also requires From and a stable ID in local@domain form.
type Message struct {
	From, ReplyTo     mail.Address
	ID, Subject, Body string
	InReplyTo         string // Bare parent message ID.
	HTML              template.HTML
	To, Cc, Bcc       []mail.Address
	References        []string // Bare ancestor IDs, oldest first.
	Headers           []Header // Additional headers, emitted in order.
	Attachments       []Attachment
	AutoReply         bool // Mark an automatic response and use a null SMTP reverse path.
}

// Header adds a single field to a message. Names use ASCII letters, digits
// and hyphens. Values use printable ASCII without leading or trailing spaces.
// The sender, recipients, threading, MIME and transport headers are reserved.
type Header struct {
	Name, Value string
}

type Attachment struct {
	Name, Type string
	Data       []byte
	ContentID  string `json:",omitempty"` // Empty for a download.
}

// HTTPSOrigin validates a configured base for links in mail. It returns
// https://host[:port] without a trailing slash. Append an application path
// beginning with a slash. Never take the origin from a request header.
func HTTPSOrigin(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		strings.HasSuffix(u.Host, ":") || strings.TrimSuffix(raw, "/") != "https://"+u.Host {
		return "", errors.New("mailer: expected an HTTPS origin")
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return "", errors.New("mailer: invalid HTTPS port")
		}
	}
	return "https://" + u.Host, nil
}

// Sender supplies the From header and Message-ID domain for outgoing mail.
type Sender struct {
	from   mail.Address
	domain string
}

// ParseSender reads a configured From address with an optional display name.
// Use an ASCII domain label (punycode) for internationalized domains.
func ParseSender(raw string) (Sender, error) {
	from, err := mail.ParseAddress(raw)
	if err != nil || !printable(raw) {
		return Sender{}, errors.New("mailer: invalid sender")
	}
	if _, err := address(from.Address, from.Name); err != nil {
		return Sender{}, err
	}
	_, domain, _ := strings.Cut(from.Address, "@")
	if nonASCII(domain) {
		return Sender{}, errors.New("mailer: sender domain must be ASCII for Message-IDs")
	}
	return Sender{*from, domain}, nil
}

// Domain returns the configured ASCII domain, for example for reply addresses.
func (s Sender) Domain() string { return s.domain }

// Message starts a message to one recipient. Use the same local ID on every
// attempt to deliver it. Encode validates the completed message.
func (s Sender) Message(id, to, subject string) Message {
	return Message{
		ID: id + "@" + s.domain, From: s.from,
		To: []mail.Address{{Address: to}}, Subject: subject,
	}
}

// ValidAddress checks whether Encode can write a single bare address.
func ValidAddress(raw string) bool {
	if len(raw) > 980 || !printable(raw) || strings.ContainsAny(raw, "<>") {
		return false
	}
	addr, err := mail.ParseAddress(raw)
	return err == nil && addr.Address == raw
}

func address(raw, name string) (string, error) {
	if !ValidAddress(raw) || !printable(name) || len(name) > 980 {
		return "", errors.New("invalid mailbox")
	}
	if name == "" {
		return raw, nil
	}
	formatted := (&mail.Address{Address: raw, Name: name}).String()
	parsed, err := mail.ParseAddress(formatted)
	if len(formatted) > 980 || err != nil || parsed.Address != raw || parsed.Name != name {
		return "", errors.New("invalid display address")
	}
	return formatted, nil
}

// Encode prepares MIME bytes without contacting a transport.
// The application selects a stable ID before handing bytes to a transport.
func (m Message) Encode(at time.Time) ([]byte, error) {
	headers, _, err := m.recipients()
	if err != nil {
		return nil, err
	}
	return m.encode(at, headers)
}

func (m Message) encode(at time.Time, headers string) ([]byte, error) {
	if !utf8.ValidString(m.Body) || !utf8.ValidString(string(m.HTML)) {
		return nil, errors.New("invalid UTF-8 in mail body")
	}
	if !validID(m.ID) {
		return nil, errors.New("invalid message ID")
	}
	if err := m.checkThread(); err != nil {
		return nil, err
	}
	if err := m.checkHeaders(); err != nil {
		return nil, err
	}
	from, err := address(m.From.Address, m.From.Name)
	if err != nil {
		return nil, err
	}
	var reply string
	if m.ReplyTo != (mail.Address{}) {
		addr, err := address(m.ReplyTo.Address, m.ReplyTo.Name)
		if err != nil {
			return nil, err
		}
		reply = "Reply-To: " + addr + "\r\n"
	}
	if len(m.Subject) > 980 || !printable(m.Subject) {
		return nil, errors.New("invalid subject")
	}
	subject := encodeSubject(m.Subject)
	var out bytes.Buffer
	fmt.Fprintf(&out, "From: %s\r\n%s%sSubject: %s\r\nDate: %s\r\nMessage-ID: <%s>\r\nMIME-Version: 1.0\r\n", from, headers, reply, subject, at.Format(time.RFC1123Z), m.ID)
	if m.AutoReply {
		out.WriteString("Auto-Submitted: auto-replied\r\n")
	}
	if m.InReplyTo != "" {
		fmt.Fprintf(&out, "In-Reply-To: <%s>\r\n", m.InReplyTo)
	}
	if len(m.References) > 0 {
		fmt.Fprintf(&out, "References: <%s>\r\n", strings.Join(m.References, ">\r\n <"))
	}
	for _, field := range m.Headers {
		fmt.Fprintf(&out, "%s: %s\r\n", field.Name, field.Value)
	}
	if err := m.writeParts(&out); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// Downloads wrap the related body and inline files. Each group retains
// the application's order without sorting the caller's slice.
func (m Message) writeParts(out io.Writer) error {
	inline, err := m.inlineCount()
	if err != nil {
		return err
	}
	var mixed *multipart.Writer
	if inline < len(m.Attachments) {
		mixed, err = container(out, nil, "mixed")
		if err != nil {
			return err
		}
	}
	if err := m.body(out, mixed, inline > 0); err != nil {
		return err
	}
	return m.files(mixed, false)
}

// WordEncoder leaves printable ASCII alone. A reader would then trim
// outer spaces and interpret a literal encoded word as header syntax.
func encodeSubject(s string) string {
	encoded := mime.QEncoding.Encode("UTF-8", s)
	if encoded != s {
		// QEncoding escapes spaces inside each word. Fold only at word boundaries.
		return strings.ReplaceAll(encoded, " ", "\r\n ")
	}
	if !strings.Contains(s, "=?") && strings.Trim(s, " ") == s {
		return s
	}
	// Only ASCII reaches here. 45 bytes plus framing fit one 75-byte word.
	var words []string
	for len(s) > 0 {
		n := min(len(s), 45)
		words = append(words, "=?UTF-8?B?"+base64.StdEncoding.EncodeToString([]byte(s[:n]))+"?=")
		s = s[n:]
	}
	return strings.Join(words, "\r\n ")
}

func printable(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool { return r < 32 || r == 127 })
}

func part(out io.Writer, parent *multipart.Writer, kind, encoding string) (io.Writer, error) {
	h := textproto.MIMEHeader{"Content-Type": {kind}}
	if encoding != "" {
		h.Set("Content-Transfer-Encoding", encoding)
	}
	if parent != nil {
		return parent.CreatePart(h)
	}
	for _, key := range []string{"Content-Type", "Content-Transfer-Encoding"} {
		if value := h.Get(key); value != "" {
			if _, err := fmt.Fprintf(out, "%s: %s\r\n", key, value); err != nil {
				return nil, err
			}
		}
	}
	if _, err := io.WriteString(out, "\r\n"); err != nil {
		return nil, err
	}
	return out, nil
}

// Choose the boundary before opening a nested part. Write directly into
// its parent so inline files do not require a second message buffer.
func container(out io.Writer, parent *multipart.Writer, kind string) (*multipart.Writer, error) {
	boundary := rand.Text()
	dst, err := part(out, parent, "multipart/"+kind+"; boundary="+boundary, "")
	if err != nil {
		return nil, err
	}
	w := multipart.NewWriter(dst)
	if err := w.SetBoundary(boundary); err != nil {
		return nil, err
	}
	return w, nil
}

func (m Message) files(group *multipart.Writer, inline bool) error {
	if group == nil {
		return nil
	}
	for _, f := range m.Attachments {
		if (f.ContentID != "") == inline {
			if err := f.add(group); err != nil {
				return err
			}
		}
	}
	return group.Close()
}

func (m Message) body(out io.Writer, parent *multipart.Writer, inline bool) error {
	if m.HTML == "" {
		return text(out, parent, "plain", m.Body)
	}
	if m.Body == "" {
		return m.htmlPart(out, parent, inline)
	}
	alt, err := container(out, parent, "alternative")
	if err != nil {
		return err
	}
	if err := text(out, alt, "plain", m.Body); err != nil {
		return err
	}
	if err := m.htmlPart(out, alt, inline); err != nil {
		return err
	}
	return alt.Close()
}

// Inline resources belong to the HTML alternative only.
func (m Message) htmlPart(out io.Writer, parent *multipart.Writer, inline bool) error {
	if !inline {
		return text(out, parent, "html", string(m.HTML))
	}
	related, err := container(out, parent, `related; type="text/html"`)
	if err != nil {
		return err
	}
	if err := text(out, related, "html", string(m.HTML)); err != nil {
		return err
	}
	return m.files(related, true)
}

func text(out io.Writer, parent *multipart.Writer, kind, body string) error {
	dst, err := part(out, parent, "text/"+kind+"; charset=utf-8", "quoted-printable")
	if err != nil {
		return err
	}
	// The quoted-printable writer remembers a bare CR across encoded
	// bytes (such as 茶) and can swallow the LF in "\r茶\n".
	// Feed it LF-only breaks so it emits each one as CRLF.
	if strings.ContainsRune(body, '\r') {
		body = strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\r", "\n")
	}
	enc := quotedprintable.NewWriter(dst)
	if _, err := io.WriteString(enc, body); err != nil {
		return err
	}
	return enc.Close()
}

// Base64 leaf parts only. Keep the filename in one place so readers
// cannot disagree about it based on Content-Type and Content-Disposition.
func attachmentType(raw string) (string, error) {
	if !printable(raw) {
		return "", errors.New("invalid attachment type")
	}
	kind, params, err := mime.ParseMediaType(raw)
	if err != nil || !strings.Contains(kind, "/") || strings.HasPrefix(kind, "multipart/") || strings.HasPrefix(kind, "message/") {
		return "", errors.New("invalid attachment type")
	}
	for key, value := range params {
		if key == "name" || key == "filename" || key == "boundary" || !printable(value) {
			return "", errors.New("invalid attachment parameter")
		}
	}
	formatted := mime.FormatMediaType(kind, params)
	if formatted == "" || len(formatted) > 980 {
		return "", errors.New("invalid attachment header")
	}
	return formatted, nil
}

func (f Attachment) add(mixed *multipart.Writer) error {
	kind, err := attachmentType(f.Type)
	if err != nil {
		return err
	}
	if !printable(f.Name) || f.Name == "" || f.Name == "." || f.Name == ".." || strings.ContainsAny(f.Name, `/\`) {
		return errors.New("invalid attachment name")
	}
	header := textproto.MIMEHeader{"Content-Type": {kind}, "Content-Transfer-Encoding": {"base64"}}
	mode := "attachment"
	if f.ContentID != "" {
		mode = "inline"
		header["Content-ID"] = []string{"<" + f.ContentID + ">"}
	}
	var disposition string
	// Ruby Mail retains the backslashes in quoted-pairs. Use an
	// extended filename parameter so both readers recover literal quotes.
	if strings.ContainsRune(f.Name, '"') {
		disposition = mode + "; filename*=utf-8''" + strings.ReplaceAll(url.QueryEscape(f.Name), "+", "%20")
	} else {
		disposition = mime.FormatMediaType(mode, map[string]string{"filename": f.Name})
	}
	if len(disposition) > 970 {
		return errors.New("attachment header too long")
	}
	header.Set("Content-Disposition", disposition)
	dst, err := mixed.CreatePart(header)
	if err != nil {
		return err
	}
	// 57 input bytes expand to a 76-character MIME line.
	var line [78]byte
	for len(f.Data) > 0 {
		n := min(57, len(f.Data))
		base64.StdEncoding.Encode(line[:], f.Data[:n])
		width := base64.StdEncoding.EncodedLen(n)
		f.Data = f.Data[n:]
		if len(f.Data) > 0 {
			width += copy(line[width:], "\r\n")
		}
		if _, err := dst.Write(line[:width]); err != nil {
			return err
		}
	}
	return nil
}

func nonASCII(s string) bool {
	return len(s) != utf8.RuneCountInString(s)
}

// CheckCapture validates recipients, headers, thread identifiers, inline references
// and attachment text for local capture. Encode also checks transport fields
// such as the sender and message ID.
func (m Message) CheckCapture() error {
	if _, err := m.Destinations(); err != nil {
		return err
	}
	if err := m.checkThread(); err != nil {
		return err
	}
	if err := m.checkHeaders(); err != nil {
		return err
	}
	if _, err := m.inlineCount(); err != nil {
		return err
	}
	// JSON would silently replace invalid UTF-8 in attachment metadata.
	for _, a := range m.Attachments {
		if !utf8.ValidString(a.Name) || !utf8.ValidString(a.Type) {
			return errors.New("invalid UTF-8 in attachment metadata")
		}
	}
	return nil
}
