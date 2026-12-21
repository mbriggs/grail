package chat

import (
	"bytes"
	"context"
	"image/png"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/mbriggs/grail/record"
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
	return d.describeAttachment(name)
}
func (d Draft) describeAttachment(name string) (MessageFile, error) {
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
	fileID, err := writeFile(ctx, tx, id, f.Filename, f.ByteSize, f.Preview, f.MediaType, f.PreviewWidth, f.PreviewHeight)
	if err != nil {
		return err
	}
	f.FileID = fileID
	if backgroundMedia(f.MediaType, f.ByteSize) {
		if err := mediaJobs.Enqueue(ctx, tx, id); err != nil {
			return err
		}
	}
	return storeParts(ctx, tx, id, d.File, d.File.Size, writeFilePart)
}

func storeParts(ctx context.Context, tx *sqlite.Tx, id int64, src io.ReaderAt, size int64, insert func(context.Context, record.DB, int64, int64, []byte) error) error {
	buf := make([]byte, min(size, partSize))
	for off := int64(0); off < size; {
		part := buf[:min(size-off, partSize)]
		if _, err := src.ReadAt(part, off); err != nil {
			return err
		}
		if err := insert(ctx, tx, id, off/partSize, part); err != nil {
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

// Attachment selects the file shown in a message. An empty FileID
// requests the current attachment at the message's permanent URL.
func (ref MessageRef) Attachment(fileID string) AttachmentRef {
	return AttachmentRef{message: ref, fileID: fileID}
}

type AttachmentRef struct {
	fileID  string
	message MessageRef
}

func (ref AttachmentRef) Preview(ctx context.Context, db record.DB) ([]byte, error) {
	m := ref.message
	return filePreview(ctx, db, m.Room, m.ID, m.Viewer.UserID, ref.fileID)
}

// File returns a request-local reader. Each part must belong to the
// same file and membership, even if the viewer leaves and rejoins.
func (ref AttachmentRef) File(ctx context.Context, db record.DB) (string, io.ReadSeeker, error) {
	m := ref.message
	file, err := fileMetadata(ctx, db, m.Room, m.ID, m.Viewer.UserID, ref.fileID)
	if err != nil {
		return "", nil, err
	}
	return file.Filename, partReader(file.ByteSize, func(index int64) ([]byte, error) {
		return fileChunk(ctx, db, m.Room, m.ID, m.Viewer.UserID, file.FileID, index, file.AccessID)
	}), nil
}

func (ref AttachmentRef) Playback(ctx context.Context, db record.DB) (io.ReadSeeker, error) {
	m := ref.message
	file, err := playbackMetadata(ctx, db, m.Room, m.ID, m.Viewer.UserID, ref.fileID)
	if err != nil {
		return nil, err
	}
	return partReader(file.PlayableSize, func(index int64) ([]byte, error) {
		return videoChunk(ctx, db, m.Room, m.ID, m.Viewer.UserID, file.FileID, index, file.AccessID)
	}), nil
}

func partReader(size int64, read func(int64) ([]byte, error)) *io.SectionReader {
	return io.NewSectionReader(&parts{size: size, index: -1, read: read}, 0, size)
}

type parts struct {
	read        func(int64) ([]byte, error)
	data        []byte
	size, index int64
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
		if err := clearFileHooks(ctx, tx, p.ID); err != nil {
			return err
		}
		if err := clearVideoParts(ctx, tx, p.ID); err != nil {
			return err
		}
		if err := trimFileParts(ctx, tx, p.ID, (file.ByteSize+partSize-1)/partSize); err != nil {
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
