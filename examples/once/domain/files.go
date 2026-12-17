package domain

import (
	"context"
	"database/sql"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/storage"
)

const FileLimit = 1 << 20

// Build the thumbnail before taking the writer lock. Undecodable files
// still have an original and a filename, just no inline representation.
func (d Draft) attachment() (MessageFile, error) {
	if d.File == nil && d.Filename == "" {
		return MessageFile{}, nil
	}
	name := storage.Filename(d.Filename)
	if name == "" || name == "." || name == ".." || len(name) > 255 || !utf8.ValidString(d.Filename) || d.File == nil || len(d.File) > FileLimit {
		return MessageFile{}, ErrBody
	}
	file := MessageFile{Filename: name, Original: d.File, MediaType: d.mediaType()}
	if preview := storage.Thumbnail(d.File, 1200, 800); preview != nil {
		file.Preview = &preview
	}
	return file, nil
}

// The type chooses playback controls only. A browser recording may be
// audio-only in a container also used for video. Downloads stay binary.
func (d Draft) mediaType() string {
	detected, _, _ := mime.ParseMediaType(http.DetectContentType(d.File))
	declared, _, _ := mime.ParseMediaType(d.DeclaredType)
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
		if len(d.File) >= 12 {
			switch string(d.File[4:12]) {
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

// File checks membership and reads only the requested representation.
func (ref MessageRef) File(ctx context.Context, db *sql.DB, preview bool) (string, []byte, error) {
	column := "f.original"
	if preview {
		column = "f.preview"
	}
	var name string
	var data []byte
	err := sqlite.ScanRow(ctx, db, `SELECT f.filename,`+column+` FROM message_files f
 JOIN messages m ON m.id=f.message_id
 JOIN memberships a ON a.room_id=m.room_id
 JOIN users u ON u.id=a.user_id AND u.status='active'
 WHERE m.room_id=? AND m.id=? AND u.id=? AND `+column+` IS NOT NULL`, []any{ref.Room, ref.ID, ref.Viewer}, &name, &data)
	return name, data, err
}
