package chat

import (
	"bytes"
	"context"
	"image/png"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/storage/media"
)

const partSize = 1 << 20
const previewLimit = 8 << 20

func imagePreview(src io.ReaderAt, size int64) ([]byte, error) {
	if size <= 0 || size > previewLimit {
		return nil, nil
	}
	data := make([]byte, size)
	if _, err := src.ReadAt(data, 0); err != nil {
		return nil, err
	}
	return storage.Thumbnail(data, 1200, 800), nil
}

// Both storage.Thumbnail and the video worker produce PNGs. Read the
// final size after orientation and resizing, without decoding the pixels.
func previewDimensions(data []byte) (int64, int64) {
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0
	}
	return int64(cfg.Width), int64(cfg.Height)
}

// Decode previews before taking the writer lock, with a separate input budget.
func (d Draft) attachment() (MessageFile, error) {
	if d.File == nil {
		return MessageFile{}, nil
	}
	name := storage.Filename(d.File.Filename)
	if name == "" || name == "." || name == ".." || len(name) > 255 || !utf8.ValidString(d.File.Filename) {
		return MessageFile{}, ErrBody
	}
	if d.File.Size < 0 || d.Limit < 0 || d.Limit > 0 && d.File.Size > d.Limit {
		return MessageFile{}, ErrBody
	}
	kind, err := d.File.MediaType()
	if err != nil {
		return MessageFile{}, err
	}
	file := MessageFile{Filename: name, ByteSize: d.File.Size, MediaType: kind}
	if strings.HasPrefix(kind, "image/") && !media.StillImage(kind) {
		preview, err := imagePreview(d.File, d.File.Size)
		if err != nil {
			return MessageFile{}, err
		}
		if preview != nil {
			file.Preview = &preview
			file.PreviewWidth, file.PreviewHeight = previewDimensions(preview)
		}
	}
	return file, nil
}

func (d Draft) store(ctx context.Context, tx *sqlite.Tx, id int64, f *MessageFile) error {
	const insert = `INSERT INTO message_files
 (message_id,filename,byte_size,preview,media_type,preview_width,preview_height)
 VALUES(?,?,?,?,?,?,?)
 ON CONFLICT(message_id) DO UPDATE SET
 file_id=excluded.file_id, filename=excluded.filename, byte_size=excluded.byte_size,
 media_type=excluded.media_type, preview=excluded.preview, preview_width=excluded.preview_width,
 preview_height=excluded.preview_height, playable_size=NULL, duration=NULL
 RETURNING file_id`
	args := []any{id, f.Filename, f.ByteSize, f.Preview, f.MediaType, f.PreviewWidth, f.PreviewHeight}
	if err := sqlite.ScanRow(ctx, tx, insert, args, &f.FileID); err != nil {
		return err
	}
	if backgroundMedia(f.MediaType, f.ByteSize) {
		if err := mediaJobs.Enqueue(ctx, tx, id); err != nil {
			return err
		}
	}
	const part = `INSERT INTO message_file_parts(message_id,position,data) VALUES(?,?,?)
 ON CONFLICT(message_id,position) DO UPDATE SET data=excluded.data
 WHERE message_file_parts.data <> excluded.data`
	return storeParts(ctx, tx, id, d.File, d.File.Size, part)
}

func storeParts(ctx context.Context, tx *sqlite.Tx, id int64, src io.ReaderAt, size int64, insert string) error {
	buf := make([]byte, min(size, partSize))
	for off := int64(0); off < size; {
		part := buf[:min(size-off, partSize)]
		if _, err := src.ReadAt(part, off); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, insert, id, off/partSize, part); err != nil {
			return err
		}
		off += int64(len(part))
	}
	return nil
}

func (p *Post) setFile(file *MessageFile) {
	p.Filename, p.MediaType, p.FileID = file.Filename, file.MediaType, file.FileID
	p.HasPreview, p.HasPlayback, p.Duration = file.Preview != nil, false, 0
	p.PreviewWidth, p.PreviewHeight = file.PreviewWidth, file.PreviewHeight
}

func (p Post) Image() bool { return p.HasPreview && !p.Video() }
func (p Post) Audio() bool { return strings.HasPrefix(p.MediaType, "audio/") }
func (p Post) Video() bool { return strings.HasPrefix(p.MediaType, "video/") }

const fileAccess = ` JOIN messages m ON m.id=f.message_id
 JOIN memberships a ON a.room_id=m.room_id
 JOIN users u ON u.id=a.user_id AND u.status='active'
 WHERE m.room_id=? AND m.id=? AND u.id=?`

// Attachment selects the file shown in a message. An empty FileID
// requests the current attachment at the message's permanent URL.
func (ref MessageRef) Attachment(fileID string) AttachmentRef {
	return AttachmentRef{message: ref, fileID: fileID}
}

type AttachmentRef struct {
	message MessageRef
	fileID  string
}

const selectedFile = fileAccess + " AND (?4='' OR f.file_id=?4)"

func (ref AttachmentRef) args() []any {
	m := ref.message
	return []any{m.Room, m.ID, m.Viewer.UserID, ref.fileID}
}

func (ref AttachmentRef) Preview(ctx context.Context, db sqlite.DB) ([]byte, error) {
	var data []byte
	err := sqlite.ScanRow(ctx, db, "SELECT f.preview FROM message_files f"+selectedFile+" AND f.preview IS NOT NULL", ref.args(), &data)
	return data, err
}

// File returns a request-local reader. Each part must belong to the
// same file and membership, even if the viewer leaves and rejoins.
func (ref AttachmentRef) File(ctx context.Context, db sqlite.DB) (string, io.ReadSeeker, error) {
	var name, fileID, accessID string
	var size int64
	err := sqlite.ScanRow(ctx, db, "SELECT f.filename,f.byte_size,f.file_id,a.access_id FROM message_files f"+selectedFile, ref.args(), &name, &size, &fileID, &accessID)
	if err != nil {
		return "", nil, err
	}
	return name, ref.message.reader(ctx, db, size, fileID, accessID, "message_file_parts"), nil
}

func (ref AttachmentRef) Playback(ctx context.Context, db sqlite.DB) (io.ReadSeeker, error) {
	var size int64
	var fileID, accessID string
	err := sqlite.ScanRow(ctx, db, "SELECT f.playable_size,f.file_id,a.access_id FROM message_files f"+selectedFile+" AND f.playable_size IS NOT NULL", ref.args(), &size, &fileID, &accessID)
	if err != nil {
		return nil, err
	}
	return ref.message.reader(ctx, db, size, fileID, accessID, "message_video_parts"), nil
}

func (ref MessageRef) reader(ctx context.Context, db sqlite.DB, size int64, fileID, accessID, table string) io.ReadSeeker {
	query := "SELECT p.data FROM " + table + " p JOIN message_files f USING(message_id)" + fileAccess + " AND p.position=? AND f.file_id=? AND a.access_id=?"
	return partReader(size, func(index int64) ([]byte, error) {
		var data []byte
		err := sqlite.ScanRow(ctx, db, query, []any{ref.Room, ref.ID, ref.Viewer.UserID, index, fileID, accessID}, &data)
		return data, err
	})
}

func partReader(size int64, read func(int64) ([]byte, error)) *io.SectionReader {
	return io.NewSectionReader(&parts{size: size, index: -1, read: read}, 0, size)
}

type parts struct {
	read        func(int64) ([]byte, error)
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
			data, err := p.read(index)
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

// Replacing the file leaves any caption and its indexed references intact.
func (d Draft) replaceFile(ctx context.Context, tx *sqlite.Tx, p *Post, file *MessageFile) error {
	if d.Detach {
		if d.File != nil {
			return ErrBody
		}
		// Deleting the file cascades to the chunks and cancels deliveries.
		if _, err := MessageFiles.Where(MessageFiles.MessageID.Eq(p.ID)).DeleteAll(ctx, tx); err != nil {
			return err
		}
		p.setFile(&MessageFile{})
		return nil
	}
	// Rotate the identity even for identical uploads. Only original chunks
	// can survive replacement, never pending deliveries or derived video.
	if p.FileID != "" {
		if _, err := tx.ExecContext(ctx, "DELETE FROM webhook_deliveries WHERE message_id=?", p.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM message_video_parts WHERE message_id=?", p.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM message_file_parts WHERE message_id=? AND position>=?", p.ID, (file.ByteSize+partSize-1)/partSize); err != nil {
			return err
		}
	}
	// rename_indexed_file updates the search index for files without a caption.
	if err := d.store(ctx, tx, p.ID, file); err != nil {
		return err
	}
	p.setFile(file)
	return nil
}
