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

	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/record"
	"golang.org/x/text/encoding/charmap"
)

const ticketLimit = 64 << 10

const ticketSchema = `
CREATE TABLE tickets(id bigserial PRIMARY KEY, agent bigint);
CREATE TABLE ticket_parts(
 ticket bigint REFERENCES tickets, position int, kind text NOT NULL,
 filename text NOT NULL, cid text NOT NULL, data bytea NOT NULL, PRIMARY KEY(ticket,position)
);`

// This mailbox accepts the mixed, related and alternative envelopes sent by the
// shop. The relay separately caps raw bytes, including headers and framing.
func (m ticketsMailbox) Process(ctx context.Context) error {
	var id int64
	if err := m.Tx.QueryRow(ctx, "INSERT INTO tickets DEFAULT VALUES RETURNING id").Scan(&id); err != nil {
		return err
	}
	return m.storeParts(ctx, id)
}

func (m ticketsMailbox) storeParts(ctx context.Context, id int64) error {
	b := ticketBody{remaining: ticketLimit}
	return b.read(m.Mail.Header, m.Mail.Body, false, func(p ticketPart) error {
		_, err := m.Tx.Exec(ctx, "INSERT INTO ticket_parts VALUES ($1,$2,$3,$4,$5,$6)", id, b.parts, p.Kind, p.Name, p.CID, p.Data)
		return err
	})
}

type ticketPart struct {
	Kind, Name, CID string
	Data            []byte
}

type ticketBody struct {
	ids              map[string]bool
	parts, remaining int
}

// Count containers as well as leaves to bound nesting. Keep filenames
// and HTML as untrusted data. Neither is a path or trusted markup.
func (b *ticketBody) read(h mail.Header, src io.Reader, related bool, save func(ticketPart) error) error {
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
		if (kind != "multipart/mixed" && kind != "multipart/alternative" && kind != "multipart/related") || params["boundary"] == "" || encoding != "" || len(h["Content-Disposition"]) > 0 {
			return ErrBounce
		}
		return b.children(multipart.NewReader(src, params["boundary"]), kind == "multipart/related", save)
	}
	p := ticketPart{Kind: kind}
	if err := b.disposition(h, related, &p); err != nil {
		return err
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
	// Transcode body text after transfer decoding and before charging the
	// shared byte budget. Preserve attachments byte for byte, even text.
	charset := strings.ToLower(params["charset"])
	if p.Name == "" {
		switch charset {
		case "", "utf-8", "us-ascii":
		case "iso-8859-1":
			src = charmap.ISO8859_1.NewDecoder().Reader(src)
		case "iso-8859-2":
			src = charmap.ISO8859_2.NewDecoder().Reader(src)
		default:
			return ErrBounce
		}
	}
	data, err := io.ReadAll(io.LimitReader(src, int64(b.remaining)+1))
	if err != nil || len(data) > b.remaining {
		return ErrBounce
	}
	if p.Name == "" && (!utf8.Valid(data) || charset == "us-ascii" && len(data) != utf8.RuneCount(data)) {
		return ErrBounce
	}
	b.remaining -= len(data)
	p.Data = data
	return save(p)
}

func (b *ticketBody) disposition(h mail.Header, related bool, p *ticketPart) error {
	if len(h["Content-Disposition"]) == 0 {
		if p.Kind != "text/plain" && p.Kind != "text/html" {
			return ErrBounce
		}
		return nil
	}
	mode, params, err := mime.ParseMediaType(h.Get("Content-Disposition"))
	p.Name = params["filename"]
	// PostgreSQL text rejects NUL and malformed UTF-8. Retry cannot help.
	if err != nil || p.Name == "" || !utf8.ValidString(p.Name) || strings.ContainsRune(p.Name, 0) {
		return ErrBounce
	}
	if mode == "attachment" {
		return nil
	}
	raw := h.Get("Content-ID")
	if mode != "inline" || !related || len(h["Content-Id"]) != 1 || !strings.HasPrefix(raw, "<") || !strings.HasSuffix(raw, ">") {
		return ErrBounce
	}
	p.CID = raw[1 : len(raw)-1]
	if _, err := (mailer.Attachment{ContentID: p.CID}).URL(); err != nil || b.ids[p.CID] {
		return ErrBounce
	}
	if b.ids == nil {
		b.ids = make(map[string]bool)
	}
	b.ids[p.CID] = true
	return nil
}

func (b *ticketBody) children(reader *multipart.Reader, related bool, save func(ticketPart) error) error {
	for i := 0; ; i++ {
		part, err := reader.NextRawPart()
		// A missing delimiter can wrap EOF. Only a final boundary is success.
		if err == io.EOF && i > 0 {
			return nil
		}
		if err != nil {
			return ErrBounce
		}
		if err := b.read(mail.Header(part.Header), part, related, save); err != nil {
			return err
		}
	}
}

// Ticket assignment comes from the support desk. Mail headers and content
// IDs confer no access, even if two customers send identical references.
func ticketImage(ctx context.Context, db record.DB, agent, ticket int64, ref string) ([]byte, error) {
	var data []byte
	err := db.QueryRow(ctx, `SELECT data FROM ticket_parts JOIN tickets ON tickets.id=ticket
 WHERE agent=$1 AND ticket=$2 AND kind='image/png' AND cid<>'' AND 'cid:'||cid=$3`, agent, ticket, ref).Scan(&data)
	return data, err
}
