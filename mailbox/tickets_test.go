package mailbox

import (
	"bytes"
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
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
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
	charset := ""
	if p.Name == "" {
		charset = strings.ToLower(params["charset"])
		if charset == "" {
			charset = "utf-8"
		}
	}
	data, err := ticketBytes(src, charset, b.remaining)
	if err != nil {
		return err
	}
	b.remaining -= len(data)
	p.Data = data
	return save(p)
}

var ticketEncodings = map[string]encoding.Encoding{
	"iso-8859-1":   charmap.ISO8859_1,
	"iso-8859-2":   charmap.ISO8859_2,
	"windows-1251": charmap.Windows1251,
	"windows-1252": charmap.Windows1252,
	"shift_jis":    japanese.ShiftJIS,
	"euc-jp":       japanese.EUCJP,
	"gbk":          simplifiedchinese.GBK,
	"big5":         traditionalchinese.Big5,
	"euc-kr":       korean.EUCKR,
}

func ticketBytes(src io.Reader, charset string, remaining int) ([]byte, error) {
	legacy := ticketEncodings[charset]
	if legacy != nil {
		src = legacy.NewDecoder().Reader(src)
	} else if charset != "" && charset != "utf-8" && charset != "us-ascii" {
		return nil, ErrBounce
	}
	data, err := io.ReadAll(io.LimitReader(src, int64(remaining)+1))
	if err != nil || len(data) > remaining {
		return nil, ErrBounce
	}
	// Legacy decoders signal bad input with U+FFFD. Literal U+FFFD is
	// valid in UTF-8 and file bytes never undergo character conversion.
	if legacy != nil && bytes.ContainsRune(data, utf8.RuneError) {
		return nil, ErrBounce
	}
	if charset != "" && (!utf8.Valid(data) || charset == "us-ascii" && len(data) != utf8.RuneCount(data)) {
		return nil, ErrBounce
	}
	return data, nil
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
