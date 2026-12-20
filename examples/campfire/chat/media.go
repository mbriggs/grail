package chat

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"strings"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/sqlite"
	record "github.com/mbriggs/grail/record/core"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/storage/media"
)

const mediaJobs sqlitejob.Queue[int64] = "messages.media"

func backgroundMedia(kind string, size int64) bool {
	return strings.HasPrefix(kind, "video/") || strings.HasPrefix(kind, "audio/") ||
		media.StillImage(kind) && size <= previewLimit
}

func PrepareMedia(db *sql.DB, render ReplacePost) job.Poll {
	return mediaJobs.Poll(db, func(ctx context.Context, _ int64, id int64) error {
		return prepareMedia(ctx, db, id, render, media.Prepare)
	})
}

// Pin the original across replacement. Run codecs without a transaction or a pool slot.
func prepareMedia(ctx context.Context, db *sql.DB, id int64, render ReplacePost, prepare func(context.Context, io.Reader, string) (media.Result, error)) error {
	var size int64
	var kind, fileID string
	err := sqlite.ScanRow(ctx, db, `SELECT byte_size,media_type,file_id FROM message_files
 WHERE message_id=? AND preview IS NULL AND playable_size IS NULL AND duration IS NULL`, []any{id}, &size, &kind, &fileID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !backgroundMedia(kind, size) {
		return nil
	}
	src := originalParts(ctx, db, id, size, fileID)
	result, err := prepare(ctx, src, kind)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if errors.Is(err, media.ErrMedia) {
		report.Send(ctx, err, report.Options{Source: "campfire.media"})
		return nil
	}
	if err != nil {
		return err
	}
	// Leave any player already in use alone. Fresh reads can show the
	// duration even before the browser requests the original.
	if result.Duration > 0 {
		_, err := db.ExecContext(ctx, "UPDATE message_files SET duration=? WHERE message_id=? AND file_id=? AND duration IS NULL", result.Duration, id, fileID)
		return err
	}
	var length *int64
	if result.MP4 != nil {
		defer result.MP4.Close()
		info, err := result.MP4.Stat()
		if err != nil {
			return err
		}
		length = new(info.Size())
	}
	if result.Warning != nil {
		report.Send(ctx, result.Warning, report.Options{Source: "campfire.media"})
	}
	width, height := previewDimensions(result.Poster)
	return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		// Either output marks a finished delivery, even if the other failed.
		var name string
		err := sqlite.ScanRow(ctx, tx, `UPDATE message_files SET preview=?,playable_size=?,preview_width=?,preview_height=?
 WHERE message_id=? AND file_id=? AND preview IS NULL AND playable_size IS NULL
 RETURNING filename`, []any{result.Poster, length, width, height, id, fileID}, &name)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if length != nil {
			if err := storeParts(ctx, tx, id, result.MP4, *length, "INSERT INTO message_video_parts(message_id,position,data) VALUES(?,?,?)"); err != nil {
				return err
			}
		}
		m, err := Messages.Find(ctx, tx, id)
		if err != nil {
			return err
		}
		bodies, err := messageBodies(ctx, tx, m.RoomID, []string{m.Body}, "")
		if err != nil {
			return err
		}
		payload, err := render(Post{
			ID: id, RoomID: m.RoomID, Body: bodies[0].content,
			FileID: fileID, Filename: name, MediaType: kind,
			HasPreview: result.Poster != nil, HasPlayback: length != nil,
			PreviewWidth: width, PreviewHeight: height,
		})
		if err != nil {
			return err
		}
		_, err = (cable.SQLite{DB: tx}).Broadcast(ctx, Topic(m.RoomID), payload)
		return err
	})
}

// Read the same original throughout processing, even across a replacement.
func originalParts(ctx context.Context, db *sql.DB, id, size int64, fileID string) *io.SectionReader {
	return partReader(size, func(index int64) ([]byte, error) {
		var data []byte
		// Only a replaced or deleted file returns no rows. A missing part
		// of the current file reads as NULL and fails partReader's size check.
		err := sqlite.ScanRow(ctx, db, `SELECT p.data FROM message_files f
 LEFT JOIN message_file_parts p ON p.message_id=f.message_id AND p.position=?
 WHERE f.message_id=? AND f.file_id=?`, []any{index, id, fileID}, &data)
		return data, err
	})
}

func repairImage(ctx context.Context, src *io.SectionReader, f *MessageFile) ([]byte, error) {
	if !media.StillImage(f.MediaType) {
		return imagePreview(src, f.ByteSize)
	}
	result, err := media.Prepare(ctx, src, f.MediaType)
	if errors.Is(err, media.ErrMedia) {
		return nil, nil
	}
	return result.Poster, err
}

// RepairPreviews rebuilds missing image thumbnails and measures existing
// previews without dimensions. Database errors stop the resumable scan.
func RepairPreviews(ctx context.Context, db *sql.DB) (repaired, skipped int64, err error) {
	missing := MessageFiles.Where(MessageFiles.Preview.IsNull(), MessageFiles.MediaType.Glob("image/*"), MessageFiles.ByteSize.Lte(previewLimit))
	err = missing.FindEach(ctx, db, record.BatchOptions[MessageFile]{Size: 100}, func(f *MessageFile) error {
		src := originalParts(ctx, db, f.MessageID, f.ByteSize, f.FileID)
		preview, err := repairImage(ctx, src, f)
		if errors.Is(err, sql.ErrNoRows) || errors.Is(err, io.ErrUnexpectedEOF) || err == nil && preview == nil {
			skipped++
			return nil
		}
		if err != nil {
			return err
		}
		n, err := f.publishPreview(ctx, db, preview)
		if err == nil {
			repaired += n
			skipped += 1 - n
		}
		return err
	})
	if err != nil {
		return repaired, skipped, err
	}
	// Read one existing PNG at a time. Some originals no longer decode
	// and a video poster does not need a second FFmpeg run.
	unmeasured := MessageFiles.Where(MessageFiles.Preview.IsNotNull(), MessageFiles.PreviewWidth.Eq(0))
	err = unmeasured.FindEach(ctx, db, record.BatchOptions[MessageFile]{Size: 1}, func(f *MessageFile) error {
		width, height := previewDimensions(*f.Preview)
		if width == 0 {
			skipped++
			return nil
		}
		n, err := unmeasured.Where(MessageFiles.MessageID.Eq(f.MessageID), MessageFiles.FileID.Eq(f.FileID)).
			UpdateAll(ctx, db, MessageFiles.PreviewWidth.Set(width), MessageFiles.PreviewHeight.Set(height))
		if err == nil {
			repaired += n
			skipped += 1 - n
		}
		return err
	})
	return repaired, skipped, err
}

func (f MessageFile) publishPreview(ctx context.Context, db *sql.DB, preview []byte) (int64, error) {
	width, height := previewDimensions(preview)
	return MessageFiles.Where(MessageFiles.MessageID.Eq(f.MessageID), MessageFiles.FileID.Eq(f.FileID),
		MessageFiles.Preview.IsNull()).UpdateAll(ctx, db, MessageFiles.Preview.Set(preview), MessageFiles.PreviewWidth.Set(width), MessageFiles.PreviewHeight.Set(height))
}
