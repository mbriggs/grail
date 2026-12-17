package domain

import (
	"context"
	"database/sql"
	"errors"
	"io"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/storage/media"
)

const mediaJobs sqlitejob.Queue[int64] = "messages.media"

func PrepareMedia(db *sql.DB, render func(Post) ([]byte, error)) job.Poll {
	return mediaJobs.Poll(db, func(ctx context.Context, _ int64, id int64) error {
		return prepareMedia(ctx, db, id, render, media.Prepare)
	})
}

// Pin the original across replacement. Run codecs without a transaction or a pool slot.
func prepareMedia(ctx context.Context, db *sql.DB, id int64, render func(Post) ([]byte, error), prepare func(context.Context, io.Reader, string) (media.Result, error)) error {
	var size int64
	var kind, fileID string
	err := sqlite.ScanRow(ctx, db, "SELECT byte_size,media_type,file_id FROM message_files WHERE message_id=? AND preview IS NULL AND duration IS NULL AND (media_type LIKE 'video/%' OR media_type LIKE 'audio/%')", []any{id}, &size, &kind, &fileID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	src := partReader(size, func(index int64) ([]byte, error) {
		var data []byte
		err := sqlite.ScanRow(ctx, db, "SELECT data FROM message_file_parts JOIN message_files USING(message_id) WHERE message_id=? AND position=? AND file_id=?", []any{id, index, fileID}, &data)
		return data, err
	})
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
	return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		// A deleted message or another delivery that published first wins.
		var name string
		err := sqlite.ScanRow(ctx, tx, "UPDATE message_files SET preview=?,playable_size=? WHERE message_id=? AND file_id=? AND preview IS NULL RETURNING filename", []any{result.Poster, length, id, fileID}, &name)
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
		payload, err := render(Post{ID: id, RoomID: m.RoomID, Body: bodies[0].content, FileID: fileID, Filename: name, MediaType: kind, HasPreview: true, HasPlayback: length != nil})
		if err != nil {
			return err
		}
		_, err = (cable.SQLite{DB: tx}).Broadcast(ctx, Topic(m.RoomID), payload)
		return err
	})
}
