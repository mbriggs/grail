package mailbox

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"errors"
	"io"
	"math"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"unicode/utf8"

	"github.com/mbriggs/grail/internal/mailid"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
)

// MIME sets shared limits for one incoming message. Zero values allow
// 8 parts including containers, 64 KiB of decoded content and 1 MiB of
// encoded body. MaxParts may be at most 128. The relay must limit the
// whole message including headers.
type MIME struct {
	MaxParts     int
	MaxBytes     int
	MaxBodyBytes int64
}

// Decode consumes msg.Body and returns decoded leaves in wire order.
// Malformed, unsupported or oversized messages return ErrBounce and no parts.
func (m MIME) Decode(msg *mail.Message) ([]Part, error) {
	var parts []Part
	err := m.Walk(msg, func(p Part) error { parts = append(parts, p); return nil })
	if err != nil {
		return nil, err
	}
	return parts, nil
}

// Walk visits each decoded leaf. It stops on the first callback error and
// returns it unchanged. A later part can fail after earlier callbacks ran.
// Stage writes in the routing transaction and return any error to the router.
func (m MIME) Walk(msg *mail.Message, visit func(Part) error) error {
	if msg == nil || msg.Body == nil || visit == nil {
		return errors.New("mailbox: MIME needs a message body and visitor")
	}
	if err := m.normalize(); err != nil {
		return err
	}
	src := &io.LimitedReader{R: msg.Body, N: m.MaxBodyBytes + 1}
	b := mimeBody{remaining: m.MaxBytes, maxParts: m.MaxParts}
	if err := b.read(msg.Header, src, container{}, visit); err != nil {
		return err
	}
	// Charge the multipart epilogue even if the MIME reader stopped at the boundary.
	if _, err := io.Copy(io.Discard, src); err != nil || src.N == 0 {
		return ErrBounce
	}
	return nil
}

func (m *MIME) normalize() error {
	if m.MaxParts == 0 {
		m.MaxParts = 8
	}
	if m.MaxBytes == 0 {
		m.MaxBytes = 64 << 10
	}
	if m.MaxBodyBytes == 0 {
		m.MaxBodyBytes = 1 << 20
	}
	if m.MaxParts < 1 || m.MaxParts > 128 || m.MaxBytes < 1 || m.MaxBytes == math.MaxInt || m.MaxBodyBytes < 1 || m.MaxBodyBytes == math.MaxInt64 {
		return errors.New("mailbox: invalid MIME limits (parts must be between 1 and 128)")
	}
	return nil
}

// Part contains the declared media type and transfer-decoded bytes.
// Body text has an empty Name and UTF-8 data. Attachments retain their
// original bytes, and one without a name is called "attachment". CID identifies
// an inline attachment. Treat names, types,
// HTML and file contents as untrusted input.
type Part struct {
	Kind, Name, CID string
	Data            []byte
}

// container is the multipart that a part is in.
type container struct {
	related bool
	digest  bool   // Its parts are messages unless they say otherwise.
	file    string // The name of the attachment that it belongs to, so its text isn't the body.
}

type mimeBody struct {
	ids                        map[string]bool
	parts, remaining, maxParts int
}

// Count containers as well as leaves to bound nesting. Keep filenames
// and HTML as untrusted data. Neither is a path or trusted markup.
func (b *mimeBody) read(h mail.Header, src io.Reader, in container, save func(Part) error) error {
	b.parts++
	if b.parts > b.maxParts || len(h["Content-Type"]) > 1 || len(h["Content-Transfer-Encoding"]) > 1 || len(h["Content-Disposition"]) > 1 {
		return ErrBounce
	}
	kind, params, err := mime.ParseMediaType(h.Get("Content-Type"))
	if len(h["Content-Type"]) == 0 {
		if kind = "text/plain"; in.digest {
			kind = "message/rfc822"
		}
	} else if err != nil || !strings.Contains(kind, "/") {
		return ErrBounce
	}
	if strings.HasPrefix(kind, "multipart/") {
		return b.multipart(h, src, kind, params, in, save)
	}
	p := Part{Kind: kind}
	if err = b.disposition(h, params["name"], in, &p); err != nil {
		return err
	}
	src, err = transferReader(src, h.Get("Content-Transfer-Encoding"))
	if err != nil {
		return err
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
	data, err := partBytes(src, charset, b.remaining)
	if err != nil {
		return err
	}
	b.remaining -= len(data)
	p.Data = data
	return save(p)
}

func (b *mimeBody) multipart(h mail.Header, src io.Reader, kind string, params map[string]string, in container, save func(Part) error) error {
	// RFC 2046 has readers treat a kind they don't know, such as signed or report, as mixed.
	switch strings.ToLower(h.Get("Content-Transfer-Encoding")) {
	case "", "7bit", "8bit":
	default:
		return ErrBounce
	}
	if params["boundary"] == "" {
		return ErrBounce
	}
	mode, name, err := dispositionOf(h)
	if err != nil {
		return err
	}
	in.related, in.digest = kind == "multipart/related", kind == "multipart/digest"
	if mode != "" && mode != "inline" { // An unknown one counts as attachment.
		in.file = cmp.Or(name, params["name"], in.file, unnamed)
	}
	return b.children(multipart.NewReader(src, params["boundary"]), in, save)
}

func transferReader(src io.Reader, encoding string) (io.Reader, error) {
	switch strings.ToLower(encoding) {
	case "", "7bit", "8bit":
		return src, nil
	case "quoted-printable":
		return quotedprintable.NewReader(src), nil
	case "base64":
		return base64.NewDecoder(base64.StdEncoding, src), nil
	default:
		return nil, ErrBounce
	}
}

var bodyEncodings = map[string]encoding.Encoding{
	"iso-8859-1":   charmap.ISO8859_1,
	"iso-8859-2":   charmap.ISO8859_2,
	"iso-8859-9":   charmap.ISO8859_9,
	"iso-8859-15":  charmap.ISO8859_15,
	"koi8-r":       charmap.KOI8R,
	"windows-1250": charmap.Windows1250,
	"windows-1251": charmap.Windows1251,
	"windows-1252": charmap.Windows1252,
	"shift_jis":    japanese.ShiftJIS,
	"euc-jp":       japanese.EUCJP,
	"iso-2022-jp":  japanese.ISO2022JP,
	"gbk":          simplifiedchinese.GBK,
	"gb2312":       simplifiedchinese.GBK, // GBK extends it, and mail programs mislabel one as the other.
	"gb18030":      simplifiedchinese.GB18030,
	"big5":         traditionalchinese.Big5,
	"euc-kr":       korean.EUCKR,
}

func partBytes(src io.Reader, charset string, remaining int) ([]byte, error) {
	legacy := bodyEncodings[charset]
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

// unnamed is what a file without a name gets, since only body text has none.
const unnamed = "attachment"

func dispositionOf(h mail.Header) (mode, name string, err error) {
	if len(h["Content-Disposition"]) == 0 {
		return "", "", nil
	}
	mode, params, err := mime.ParseMediaType(h.Get("Content-Disposition"))
	if err != nil {
		return "", "", ErrBounce
	}
	return mode, params["filename"], nil
}

// disposition decides whether a leaf is body text or a file. Mail programs often leave out
// a picture's disposition, its name or both.
func (b *mimeBody) disposition(h mail.Header, typeName string, in container, p *Part) error {
	text := p.Kind == "text/plain" || p.Kind == "text/html"
	mode, name, err := dispositionOf(h)
	if err != nil {
		return err
	}
	name = cmp.Or(name, typeName)
	if text && in.file == "" && name == "" && (mode == "" || mode == "inline") {
		return nil
	}
	p.Name = cmp.Or(name, in.file, unnamed)
	// PostgreSQL text rejects NUL and malformed UTF-8. Retry cannot help.
	if !utf8.ValidString(p.Name) || strings.ContainsRune(p.Name, 0) {
		return ErrBounce
	}
	if mode == "attachment" || in.file != "" { // The IDs in an attached message are its own.
		return nil
	}
	if in.related && mode == "inline" {
		return b.inlineID(h, p)
	}
	// Nothing says that the text refers to this file, so a bad ID only loses the reference.
	if err := b.inlineID(h, p); err != nil {
		p.CID = ""
	}
	return nil
}

func (b *mimeBody) inlineID(h mail.Header, p *Part) error {
	raw := h.Get("Content-ID")
	if len(h["Content-Id"]) != 1 || !strings.HasPrefix(raw, "<") || !strings.HasSuffix(raw, ">") {
		return ErrBounce
	}
	id := raw[1 : len(raw)-1]
	if !mailid.Incoming(id) || b.ids[id] {
		return ErrBounce
	}
	p.CID = id
	if b.ids == nil {
		b.ids = make(map[string]bool)
	}
	b.ids[id] = true
	return nil
}

func (b *mimeBody) children(reader *multipart.Reader, in container, save func(Part) error) error {
	for i := 0; ; i++ {
		part, err := reader.NextRawPart()
		// A missing delimiter can wrap EOF. Only a final boundary is success.
		if err == io.EOF && i > 0 {
			return nil
		}
		if err != nil {
			return ErrBounce
		}
		if err := b.read(mail.Header(part.Header), part, in, save); err != nil {
			return err
		}
	}
}
