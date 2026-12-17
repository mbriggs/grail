package domain

import (
	"context"
	"database/sql"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/storage"
)

const partSize = 1 << 20

// Only read the signature for large files. Thumbnail work happens before
// the writer lock and has a separate input budget.
func (d Draft) attachment() (MessageFile, error) {
	if d.File == nil && d.Filename == "" {
		return MessageFile{}, nil
	}
	name := storage.Filename(d.Filename)
	if name == "" || name == "." || name == ".." || len(name) > 255 || !utf8.ValidString(d.Filename) {
		return MessageFile{}, ErrBody
	}
	if d.File == nil || d.Size < 0 || d.Limit < 0 || d.Limit > 0 && d.Size > d.Limit {
		return MessageFile{}, ErrBody
	}
	n := d.Size
	if n > 8<<20 {
		n = 512
	}
	data := make([]byte, n)
	if n != 0 {
		if _, err := d.File.ReadAt(data, 0); err != nil {
			return MessageFile{}, err
		}
	}
	file := MessageFile{Filename: name, ByteSize: d.Size, MediaType: mediaType(data, d.DeclaredType)}
	if n == d.Size && strings.HasPrefix(file.MediaType, "image/") {
		if preview := storage.Thumbnail(data, 1200, 800); preview != nil {
			file.Preview = &preview
		}
	}
	return file, nil
}

func (d Draft) store(ctx context.Context, tx *sqlite.Tx, id int64, f MessageFile) error {
	if _, err := tx.ExecContext(ctx, "INSERT INTO message_files(message_id,filename,byte_size,preview,media_type) VALUES(?,?,?,?,?)", id, f.Filename, f.ByteSize, f.Preview, f.MediaType); err != nil {
		return err
	}
	buf := make([]byte, min(d.Size, partSize))
	for off := int64(0); off < d.Size; {
		part := buf[:min(d.Size-off, partSize)]
		if _, err := d.File.ReadAt(part, off); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO message_file_parts(message_id,position,data) VALUES(?,?,?)", id, off/partSize, part); err != nil {
			return err
		}
		off += int64(len(part))
	}
	return nil
}

// The type chooses playback controls only. A browser recording may be
// audio-only in a container also used for video. Downloads stay binary.
func mediaType(data []byte, hint string) string {
	detected, _, _ := mime.ParseMediaType(http.DetectContentType(data))
	declared, _, _ := mime.ParseMediaType(hint)
	switch detected {
	case "video/webm", "video/mp4":
		if declared == "audio/"+strings.TrimPrefix(detected, "video/") {
			return declared
		}
	case "application/ogg":
		if declared == "video/ogg" {
			return declared
		}
		return "audio/ogg"
	case "application/octet-stream":
		if len(data) >= 12 {
			switch string(data[4:12]) {
			case "ftypqt  ":
				return "video/quicktime"
			case "ftypM4A ":
				return "audio/mp4"
			}
		}
	}
	return detected
}

func (p Post) Audio() bool { return strings.HasPrefix(p.MediaType, "audio/") }
func (p Post) Video() bool { return strings.HasPrefix(p.MediaType, "video/") }

const fileAccess = ` JOIN messages m ON m.id=f.message_id
 JOIN memberships a ON a.room_id=m.room_id
 JOIN users u ON u.id=a.user_id AND u.status='active'
 WHERE m.room_id=? AND m.id=? AND u.id=?`

func (ref MessageRef) Preview(ctx context.Context, db *sql.DB) ([]byte, error) {
	var data []byte
	err := sqlite.ScanRow(ctx, db, "SELECT f.preview FROM message_files f"+fileAccess+" AND f.preview IS NOT NULL", []any{ref.Room, ref.ID, ref.Viewer}, &data)
	return data, err
}

// File returns a request-local reader. Immutable parts and non-reused
// message IDs let us release the database connection between reads.
func (ref MessageRef) File(ctx context.Context, db *sql.DB) (string, io.ReadSeeker, error) {
	var name string
	var size int64
	err := sqlite.ScanRow(ctx, db, "SELECT f.filename,f.byte_size FROM message_files f"+fileAccess, []any{ref.Room, ref.ID, ref.Viewer}, &name, &size)
	if err != nil {
		return "", nil, err
	}
	src := &parts{ctx: ctx, db: db, ref: ref, size: size, index: -1}
	return name, io.NewSectionReader(src, 0, size), nil
}

type parts struct {
	ctx         context.Context
	db          *sql.DB
	ref         MessageRef
	size, index int64
	data        []byte
}

func (p *parts) ReadAt(dst []byte, off int64) (int, error) {
	n := 0
	for len(dst) > 0 {
		if off >= p.size {
			return n, io.EOF
		}
		index := off / partSize
		if index != p.index {
			var data []byte
			err := sqlite.ScanRow(p.ctx, p.db, "SELECT f.data FROM message_file_parts f"+fileAccess+" AND f.position=?", []any{p.ref.Room, p.ref.ID, p.ref.Viewer, index}, &data)
			if err != nil {
				return n, err
			}
			if int64(len(data)) != min(partSize, p.size-index*partSize) {
				return n, io.ErrUnexpectedEOF
			}
			p.index, p.data = index, data
		}
		count := copy(dst, p.data[off%partSize:])
		dst = dst[count:]
		n += count
		off += int64(count)
	}
	return n, nil
}
