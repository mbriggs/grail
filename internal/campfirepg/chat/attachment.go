package chat

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/richtext"
	"github.com/mbriggs/grail/storage"
)

const MaxFileSize = 5 << 20

var ErrFile = errors.New("Choose one file up to 5 MiB with a valid filename.")

type Upload struct {
	Filename string
	Data     []byte
}

type preparedPost struct {
	doc               *richtext.Document
	text, markup      string
	filename          string
	original, preview []byte
	remove            bool
}

func hasAttachments(body string) bool {
	body = strings.ToLower(body)
	return strings.Contains(body, "<action-text-attachment") || strings.Contains(body, "data-trix-attachment")
}

// Parse and resize before acquiring a room lock.
func (p Post) prepare() (preparedPost, error) {
	var result preparedPost
	if len(p.Body) > 32768 || !validText(p.Body) {
		return result, ErrBody
	}
	result.text = p.Body
	if p.Rich && p.Attachables != nil && hasAttachments(p.Body) {
		doc, err := richtext.Scan(p.Body, p.Attachables.Verify)
		if err != nil {
			return result, ErrBody
		}
		result.doc = &doc
	} else if p.Rich {
		doc, err := richtext.Parse(p.Body)
		if err != nil {
			return result, ErrBody
		}
		result.markup = string(doc.HTML)
		result.text = doc.Text
	}
	if strings.TrimSpace(result.text) == "" {
		result.text = ""
		result.markup = ""
	}
	result.remove = p.RemoveFile
	if f := p.File; f != nil {
		name := storage.Filename(f.Filename)
		if p.RemoveFile || f.Data == nil || len(f.Data) > MaxFileSize || name == "" || name == "." || name == ".." || len(name) > 255 {
			return result, ErrFile
		}
		result.filename = name
		result.original = f.Data
		result.preview = storage.Thumbnail(f.Data, 1200, 800)
	}
	return result, nil
}

func (p preparedPost) fields(ctx context.Context, tx pgx.Tx, room int64, current Message) ([]record.Assignment[Message], error) {
	if p.doc != nil {
		resolved, err := resolveInline(ctx, tx, map[int64][]string{room: p.doc.References()}, true)
		if err != nil {
			return nil, err
		}
		p.markup, p.text, err = p.doc.Stored(resolved[room].Labels, Unavailable, "#")
		if err != nil || len(p.markup) > 32768 || !validText(p.text) {
			return nil, ErrBody
		}
		if strings.TrimSpace(p.text) == "" {
			p.text, p.markup = "", ""
		}
	}
	keep := current.Filename != "" && !p.remove
	if p.text == "" && p.filename == "" && !keep {
		return nil, ErrBody
	}
	fields := []record.Assignment[Message]{Messages.Body.Set(p.text), Messages.BodyHtml.Set(p.markup)}
	if p.filename != "" || p.remove {
		fields = append(fields, Messages.Filename.Set(p.filename), Messages.ByteSize.Set(int64(len(p.original))), Messages.HasPreview.Set(p.preview != nil))
	}
	return fields, nil
}

func (p preparedPost) saveFile(ctx context.Context, tx pgx.Tx, id int64) error {
	f := MessageFiles
	if p.remove {
		_, err := f.Where(f.MessageID.Eq(id)).DeleteAll(ctx, tx)
		return err
	}
	if p.filename == "" {
		return nil
	}
	// Skip writing another copy of the bytes on an identical re-upload.
	changed := f.OriginalColumn.Expr().IsDistinctFromExpr(f.OriginalColumn.Excluded()).Or(
		f.Preview.Expr().IsDistinctFromExpr(f.Preview.Excluded()))
	rows := []record.Row[MessageFile]{{f.MessageID.Set(id), f.OriginalColumn.Set(p.original), f.Preview.Set(p.preview)}}
	stmt, err := MessageFiles.BuildUpsert(rows, record.UpsertOptions[MessageFile]{
		// Copy the UUID allocated for the replacement. An
		// unchanged file keeps its identity even when the caption changes.
		UpdateSet: record.Row[MessageFile]{
			f.OriginalColumn.SetExpr(f.OriginalColumn.Excluded()), f.Preview.SetExpr(f.Preview.Excluded()), f.FileID.SetExpr(f.FileID.Excluded()),
		},
		UpdateWhere: []record.Predicate[MessageFile]{changed},
	})
	if err != nil {
		return err
	}
	_, err = record.Exec(ctx, tx, stmt)
	return err
}

// Formatted rechecks stored HTML at the rendering boundary, including imports.
func (m Message) Formatted() richtext.Content {
	if m.BodyHtml == "" {
		return richtext.Content{}
	}
	doc, _ := richtext.Parse(m.BodyHtml)
	return doc
}

const downloadChunk = 1 << 20

// Download is a request-scoped reader. ServeContent can seek without fetching
// the intervening bytes. A slow reader holds no connection between chunks.
type Download struct {
	FileID     pgtype.UUID
	Filename   string
	UpdatedAt  time.Time
	Size       int64
	Err        error
	start, pos int64
	data       pgtype.PreallocBytes
	fetch      func(int64, *pgtype.PreallocBytes) error
}

func (d *Download) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += d.pos
	case io.SeekEnd:
		offset += d.Size
	default:
		return d.pos, errors.New("invalid attachment seek")
	}
	if offset < 0 || offset > d.Size {
		return d.pos, errors.New("attachment offset outside file")
	}
	d.pos = offset
	return offset, nil
}

func (d *Download) Read(p []byte) (int, error) {
	if d.Err != nil {
		return 0, d.Err
	}
	if d.pos == d.Size {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	if d.pos < d.start || d.pos-d.start >= int64(len(d.data)) {
		d.start = d.pos
		d.Err = d.fetch(d.pos, &d.data)
		if d.Err != nil {
			return 0, d.Err
		}
		if len(d.data) == 0 {
			d.Err = io.ErrUnexpectedEOF
			return 0, d.Err
		}
	}
	n := copy(p, d.data[d.pos-d.start:])
	d.pos += int64(n)
	return n, nil
}

// Small files need one query. For larger files read only the sniffing prefix
// until the client selects a range. Pin the physical file version and the
// membership for this response only. Rejoining cannot revive an old stream.
func (u User) Attachment(ctx context.Context, db record.DB, roomID, id int64, preview bool) (*Download, error) {
	column := "f.original"
	if preview {
		column = "f.preview"
	}
	source := ` FROM messages m JOIN message_files f ON f.message_id=m.id
 JOIN memberships mm ON mm.room_id=m.room_id
 WHERE mm.user_id=$1 AND m.room_id=$2 AND m.id=$3 AND ` + column + ` IS NOT NULL`
	var d Download
	var member int64
	var version, tuple string
	err := db.QueryRow(ctx, `SELECT f.file_id,m.filename,m.updated_at,mm.id,f.xmin::text,f.ctid::text,octet_length(`+column+`),
 substring(`+column+` from 1 for CASE WHEN octet_length(`+column+`)>$4 THEN 512 ELSE $4 END)`+source,
		u.ID, roomID, id, downloadChunk).Scan(&d.FileID, &d.Filename, &d.UpdatedAt, &member, &version, &tuple, &d.Size, &d.data)
	if err != nil {
		return nil, err
	}
	d.fetch = func(offset int64, data *pgtype.PreallocBytes) error {
		return db.QueryRow(ctx, `SELECT substring(`+column+` from $4 for $5)`+source+`
   AND mm.id=$6 AND f.xmin::text=$7 AND f.ctid::text=$8 AND m.updated_at=$9`,
			u.ID, roomID, id, offset+1, downloadChunk, member, version, tuple, d.UpdatedAt).Scan(data)
	}
	return &d, nil
}

func (m Message) PlainText() string {
	if m.Body == "" {
		return m.Filename
	}
	return m.Body
}

func (u User) FileReference(ctx context.Context, db record.DB, room, message int64) (string, string, time.Time, error) {
	var file string
	var name string
	var updated time.Time
	err := db.QueryRow(ctx, `SELECT f.file_id::text,m.filename,m.updated_at FROM messages m
 JOIN message_files f ON f.message_id=m.id JOIN memberships mm ON mm.room_id=m.room_id
 WHERE m.id=$1 AND m.room_id=$2 AND mm.user_id=$3`, message, room, u.ID).Scan(&file, &name, &updated)
	return file, name, updated, err
}
