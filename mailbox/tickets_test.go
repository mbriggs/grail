package mailbox

import (
	"context"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"unicode/utf8"
)

const ticketLimit = 64 << 10

const ticketSchema = `
CREATE TABLE tickets(id bigserial PRIMARY KEY);
CREATE TABLE ticket_parts(
 ticket bigint REFERENCES tickets, position int, kind text NOT NULL,
 filename text NOT NULL, data bytea NOT NULL, PRIMARY KEY(ticket,position)
);`

// This mailbox accepts the mixed and alternative envelopes sent by the
// shop. The relay separately caps raw bytes, including headers and framing.
func (m ticketsMailbox) Process(ctx context.Context) error {
	var id int64
	if err := m.Tx.QueryRow(ctx, "INSERT INTO tickets DEFAULT VALUES RETURNING id").Scan(&id); err != nil {
		return err
	}
	b := ticketBody{remaining: ticketLimit}
	return b.read(m.Mail.Header, m.Mail.Body, func(kind, name string, data []byte) error {
		_, err := m.Tx.Exec(ctx, "INSERT INTO ticket_parts VALUES ($1,$2,$3,$4,$5)", id, b.parts, kind, name, data)
		return err
	})
}

type ticketBody struct {
	parts, remaining int
}

// Count containers as well as leaves to bound nesting. Keep filenames
// and HTML as untrusted data. Neither is a path or trusted markup.
func (b *ticketBody) read(h mail.Header, src io.Reader, save func(string, string, []byte) error) error {
	b.parts++
	if b.parts > 8 || len(h["Content-Type"]) > 1 || len(h["Content-Transfer-Encoding"]) > 1 || len(h["Content-Disposition"]) > 1 {
		return ErrBounce
	}
	kind, params, err := mime.ParseMediaType(h.Get("Content-Type"))
	if len(h["Content-Type"]) == 0 {
		kind = "text/plain"
	} else if err != nil || !strings.Contains(kind, "/") {
		return ErrBounce
	}
	encoding := strings.ToLower(h.Get("Content-Transfer-Encoding"))
	if strings.HasPrefix(kind, "multipart/") {
		if (kind != "multipart/mixed" && kind != "multipart/alternative") || params["boundary"] == "" || encoding != "" || len(h["Content-Disposition"]) > 0 {
			return ErrBounce
		}
		return b.children(multipart.NewReader(src, params["boundary"]), save)
	}
	var name string
	if len(h["Content-Disposition"]) != 0 {
		disposition, params, err := mime.ParseMediaType(h.Get("Content-Disposition"))
		if err != nil || disposition != "attachment" || params["filename"] == "" {
			return ErrBounce
		}
		name = params["filename"]
		// PostgreSQL text rejects NUL and malformed UTF-8. These inputs
		// cannot succeed on retry.
		if !utf8.ValidString(name) || strings.ContainsRune(name, 0) {
			return ErrBounce
		}
	} else if kind != "text/plain" && kind != "text/html" {
		return ErrBounce
	}
	switch encoding {
	case "", "7bit", "8bit":
	case "quoted-printable":
		src = quotedprintable.NewReader(src)
	case "base64":
		src = base64.NewDecoder(base64.StdEncoding, src)
	default:
		return ErrBounce
	}
	data, err := io.ReadAll(io.LimitReader(src, int64(b.remaining)+1))
	if err != nil || len(data) > b.remaining {
		return ErrBounce
	}
	b.remaining -= len(data)
	return save(kind, name, data)
}

func (b *ticketBody) children(reader *multipart.Reader, save func(string, string, []byte) error) error {
	for i := 0; ; i++ {
		part, err := reader.NextRawPart()
		// A missing delimiter can wrap EOF. Only a final boundary is success.
		if err == io.EOF && i > 0 {
			return nil
		}
		if err != nil {
			return ErrBounce
		}
		if err := b.read(mail.Header(part.Header), part, save); err != nil {
			return err
		}
	}
}
