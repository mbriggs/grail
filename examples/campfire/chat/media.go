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
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/storage/media"
)

const mediaJobs sqlitejob.Queue[int64] = "messages.media"

func backgroundMedia(kind string, size int64) bool {
	return strings.HasPrefix(kind, "video/") || strings.HasPrefix(kind, "audio/") ||
		media.StillImage(kind) && size <= previewLimit
}

func PrepareMedia(db *sql.DB, render ReplacePost) (job.Poll, error) {
	return mediaJobs.Handle(func(ctx context.Context, _ int64, id int64) error {
		return prepareMedia(ctx, db, id, render, media.Prepare)
	}).Poll(db)
}

// Pin the original across replacement. Run codecs without a transaction or a pool slot.
func prepareMedia(ctx context.Context, db *sql.DB, id int64, render ReplacePost, prepare func(context.Context, io.Reader, string) (media.Result, error)) error {
	records := sqlite.Wrap(db)
	file, err := pendingMedia(ctx, records, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	kind, size, fileID := file.MediaType, file.ByteSize, file.FileID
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
	if result.MP4 != nil {
		defer func() { report.Send(ctx, result.MP4.Close(), report.Options{Source: "campfire.media"}) }()
	}
	report.Send(ctx, result.Warning, report.Options{Source: "campfire.media"})
	// Leave any player already in use alone. Fresh reads can show the
	// duration even before the browser requests the original.
	if result.Duration > 0 {
		return saveDuration(ctx, records, result.Duration, id, fileID)
	}
	var length *int64
	if result.MP4 != nil {
		info, err := result.MP4.Stat()
		if err != nil {
			return err
		}
		length = new(info.Size())
	}
	width, height := previewDimensions(result.Poster)
	return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		// Either output marks a finished delivery, even if the other failed.
		name, err := savePlayback(ctx, tx, result.Poster, length, width, height, id, fileID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if length != nil {
			if storeErr := storeParts(ctx, tx, id, result.MP4, *length, writeVideoPart); storeErr != nil {
				return storeErr
			}
		}
		m, err := Messages.Find(ctx, tx, id)
		if err != nil {
			return err
		}
		bodies, err := (attachments{cards: []Post{{Filename: name}}}).render(ctx, tx, m.RoomID, []string{m.Body})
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
		// Only a replaced or deleted file returns no rows. A missing part
		// of the current file reads as NULL and fails partReader's size check.
		return originalPart(ctx, sqlite.Wrap(db), index, id, fileID)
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
	records := sqlite.Wrap(db)
	missing := MessageFiles.Where(MessageFiles.Preview.IsNull(), MessageFiles.MediaType.Glob("image/*"), MessageFiles.ByteSize.Lte(previewLimit))
	err = missing.FindEach(ctx, records, record.BatchOptions[MessageFile]{Size: 100}, func(f *MessageFile) error {
		src := originalParts(ctx, db, f.MessageID, f.ByteSize, f.FileID)
		preview, repairImageErr := repairImage(ctx, src, f)
		if errors.Is(repairImageErr, sql.ErrNoRows) || errors.Is(repairImageErr, io.ErrUnexpectedEOF) || repairImageErr == nil && preview == nil {
			skipped++
			return nil
		}
		if repairImageErr != nil {
			return repairImageErr
		}
		n, repairImageErr := f.publishPreview(ctx, db, preview)
		if repairImageErr == nil {
			repaired += n
			skipped += 1 - n
		}
		return repairImageErr
	})
	if err != nil {
		return repaired, skipped, err
	}
	// Read one existing PNG at a time. Some originals no longer decode
	// and a video poster does not need a second FFmpeg run.
	unmeasured := MessageFiles.Where(MessageFiles.Preview.IsNotNull(), MessageFiles.PreviewWidth.Eq(0))
	err = unmeasured.FindEach(ctx, records, record.BatchOptions[MessageFile]{Size: 1}, func(f *MessageFile) error {
		width, height := previewDimensions(*f.Preview)
		if width == 0 {
			skipped++
			return nil
		}
		n, updateAllErr := unmeasured.Where(MessageFiles.MessageID.Eq(f.MessageID), MessageFiles.FileID.Eq(f.FileID)).
			UpdateAll(ctx, records, MessageFiles.PreviewWidth.Set(width), MessageFiles.PreviewHeight.Set(height))
		if updateAllErr == nil {
			repaired += n
			skipped += 1 - n
		}
		return updateAllErr
	})
	return repaired, skipped, err
}

func (f MessageFile) publishPreview(ctx context.Context, db *sql.DB, preview []byte) (int64, error) {
	width, height := previewDimensions(preview)
	return MessageFiles.Where(MessageFiles.MessageID.Eq(f.MessageID), MessageFiles.FileID.Eq(f.FileID),
		MessageFiles.Preview.IsNull()).UpdateAll(ctx, sqlite.Wrap(db), MessageFiles.Preview.Set(preview), MessageFiles.PreviewWidth.Set(width), MessageFiles.PreviewHeight.Set(height))
}
