// Package outbound exercises MIME composition for the Stockroom mail trial.
package outbound

import (
	"bytes"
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
	"strings"
	"time"
	"unicode/utf8"

	"grail/mailer"
)

type Letter struct {
	mailer.Message
	From, ID string
	HTML     template.HTML
	Files    []File
}

type File struct {
	Name, Type string
	Data       []byte
}

// ValidAddress checks whether Encode can write a single bare address.
func ValidAddress(raw string) bool {
	if len(raw) > 980 || !printable(raw) || strings.ContainsAny(raw, "<>") {
		return false
	}
	addr, err := mail.ParseAddress(raw)
	return err == nil && addr.Address == raw
}

// Encode accepts one bare address per header and a bare message ID.
// The application selects a stable ID before handing bytes to a transport.
func (l Letter) Encode(at time.Time) ([]byte, error) {
	if !utf8.ValidString(l.Body) || !utf8.ValidString(string(l.HTML)) {
		return nil, errors.New("invalid UTF-8 in mail body")
	}
	for _, raw := range []string{l.From, l.Recipient, l.ID} {
		if !ValidAddress(raw) {
			return nil, errors.New("invalid mailbox or message ID")
		}
	}
	if len(l.Subject) > 980 || !printable(l.Subject) {
		return nil, errors.New("invalid subject")
	}
	subject := encodeSubject(l.Subject)
	if len(subject) > 980 {
		return nil, errors.New("invalid subject")
	}
	var out bytes.Buffer
	fmt.Fprintf(&out, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s>\r\nMIME-Version: 1.0\r\n", l.From, l.Recipient, subject, at.Format(time.RFC1123Z), l.ID)
	if len(l.Files) == 0 {
		if err := l.body(&out, nil); err != nil {
			return nil, err
		}
	} else {
		mixed := multipart.NewWriter(&out)
		fmt.Fprintf(&out, "Content-Type: multipart/mixed; boundary=%s\r\n\r\n", mixed.Boundary())
		if err := l.body(&out, mixed); err != nil {
			return nil, err
		}
		for _, f := range l.Files {
			if err := f.add(mixed); err != nil {
				return nil, err
			}
		}
		if err := mixed.Close(); err != nil {
			return nil, err
		}
	}
	return out.Bytes(), nil
}

// WordEncoder leaves printable ASCII alone. A reader would then trim
// outer spaces and interpret a literal encoded word as header syntax.
func encodeSubject(s string) string {
	encoded := mime.QEncoding.Encode("UTF-8", s)
	if encoded != s || (!strings.Contains(s, "=?") && strings.Trim(s, " ") == s) {
		return encoded
	}
	// Only ASCII reaches here. 45 bytes plus framing fit one 75-byte word.
	var words []string
	for len(s) > 0 {
		n := min(len(s), 45)
		words = append(words, "=?UTF-8?B?"+base64.StdEncoding.EncodeToString([]byte(s[:n]))+"?=")
		s = s[n:]
	}
	return strings.Join(words, " ")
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
			fmt.Fprintf(out, "%s: %s\r\n", key, value)
		}
	}
	io.WriteString(out, "\r\n")
	return out, nil
}

func (l Letter) body(out io.Writer, parent *multipart.Writer) error {
	if l.HTML == "" {
		return text(out, parent, "plain", l.Body)
	}
	// Choose the boundary before opening the container part.
	var alternatives bytes.Buffer
	alt := multipart.NewWriter(&alternatives)
	if err := text(&alternatives, alt, "plain", l.Body); err != nil {
		return err
	}
	if err := text(&alternatives, alt, "html", string(l.HTML)); err != nil {
		return err
	}
	if err := alt.Close(); err != nil {
		return err
	}
	dst, err := part(out, parent, "multipart/alternative; boundary="+alt.Boundary(), "")
	if err != nil {
		return err
	}
	_, err = alternatives.WriteTo(dst)
	return err
}

func text(out io.Writer, parent *multipart.Writer, kind, body string) error {
	dst, err := part(out, parent, "text/"+kind+"; charset=utf-8", "quoted-printable")
	if err != nil {
		return err
	}
	enc := quotedprintable.NewWriter(dst)
	if _, err := io.WriteString(enc, body); err != nil {
		return err
	}
	return enc.Close()
}

func (f File) add(mixed *multipart.Writer) error {
	kind, params, err := mime.ParseMediaType(f.Type)
	if err != nil || !strings.Contains(kind, "/") || len(params) != 0 || strings.HasPrefix(kind, "multipart/") || !printable(f.Name) || f.Name == "" || strings.ContainsAny(f.Name, `/\`) {
		return errors.New("invalid attachment")
	}
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": f.Name})
	if len(disposition) > 970 || len(kind) > 980 {
		return errors.New("attachment header too long")
	}
	dst, err := mixed.CreatePart(textproto.MIMEHeader{"Content-Type": {kind}, "Content-Disposition": {disposition}, "Content-Transfer-Encoding": {"base64"}})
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
