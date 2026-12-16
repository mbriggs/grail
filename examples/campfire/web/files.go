package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
)

const maxFormBytes = 6 << 20

// After form parsing and CSRF validation, bound concurrent file handlers
// across avatars, emoji and messages. Plain multipart posts need no slot.
func limitUploads(next http.Handler) http.Handler {
	slots := make(chan struct{}, 2)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.MultipartForm != nil && len(r.MultipartForm.File) != 0 {
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			default:
				w.Header().Set("Retry-After", "1")
				http.Error(w, "Uploads busy. Try again.", http.StatusServiceUnavailable)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

var errMessageFields = errors.New("Invalid message fields.")

// Go separates files from text. A file cannot supply a scalar, even
// when the same form also contains one ordinary value for that field.
func invalidScalars(r *http.Request, fields ...string) bool {
	for _, field := range fields {
		if len(r.PostForm[field]) > 1 || r.MultipartForm != nil && len(r.MultipartForm.File[field]) != 0 {
			return true
		}
	}
	return false
}

func (a *app) postParams(r *http.Request) (chat.Post, error) {
	if invalidScalars(r, "message[body]", "message[format]", "message[client_message_id]", "message[remove_attachment]") {
		return chat.Post{}, errMessageFields
	}
	p := chat.Post{
		Attachables: a.links,
		Body:        r.PostForm.Get("message[body]"),
		Rich:        r.PostForm.Get("message[format]") == "html",
		ClientID:    r.PostForm.Get("message[client_message_id]"),
		RemoveFile:  r.PostForm.Get("message[remove_attachment]") == "1",
	}
	var err error
	p.File, err = singleUpload(r, "message[attachment]", chat.MaxFileSize, chat.ErrFile)
	return p, err
}

func singleUpload(r *http.Request, key string, limit int64, invalid error) (*chat.Upload, error) {
	header, ok := web.SingleFile(r, key, limit)
	if !ok {
		return nil, invalid
	}
	if header == nil {
		return nil, nil
	}
	file, err := header.Open()
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, invalid
	}
	return &chat.Upload{Filename: header.Filename, Data: data}, nil
}

func (a *app) file(preview bool) func(http.ResponseWriter, *http.Request, messageRequest) error {
	return func(w http.ResponseWriter, r *http.Request, q messageRequest) error {
		f, err := q.user.Attachment(r.Context(), a.db, q.roomID, q.messageID, preview)
		if err != nil {
			return err
		}
		if values, ok := r.URL.Query()["file"]; ok && (len(values) != 1 || values[0] != f.FileID.String()) {
			return pgx.ErrNoRows
		}
		// Message URLs survive edits. Never send a replacement under the
		// filename of a picture still open in another viewer's room.
		if rev := r.URL.Query().Get("revision"); rev != "" && rev != strconv.FormatInt(f.UpdatedAt.UnixMicro(), 10) {
			http.NotFound(w, r)
			return nil
		}
		// Report backend faults, but keep ordinary revocation quiet.
		defer func() {
			if f.Err != nil && !errors.Is(f.Err, pgx.ErrNoRows) && r.Context().Err() == nil {
				report.Send(r.Context(), f.Err, report.Options{Source: "campfire.attachment", Unhandled: true})
			}
		}()
		if preview {
			storage.ServePNG(w, r, f)
		} else {
			if r.URL.Query().Has("revision") {
				var prefix [512]byte
				n, err := f.Read(prefix[:])
				if err != nil && !errors.Is(err, io.EOF) {
					return err
				}
				w.Header().Set("X-File-Type", http.DetectContentType(prefix[:n]))
			}
			storage.ServeDownload(w, r, f.Filename, f)
		}
		return nil
	}
}

// A filename only hints that the browser should offer playback. The file
// endpoint keeps its binary download headers regardless of the extension.
func (ApplicationHelper) AudioFile(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".mp3", ".wav", ".ogg", ".oga", ".opus", ".m4a", ".aac", ".flac", ".weba":
		return true
	}
	return false
}

// Issue a reference only on demand, outside shared timeline fragments.
func (a *app) fileReference(w http.ResponseWriter, r *http.Request, q messageRequest) error {
	var file string
	var name string
	var updated time.Time
	err := a.db.QueryRow(r.Context(), `SELECT f.file_id::text,m.filename,m.updated_at FROM messages m
 JOIN message_files f ON f.message_id=m.id JOIN memberships mm ON mm.room_id=m.room_id
 WHERE m.id=$1 AND m.room_id=$2 AND mm.user_id=$3`, q.messageID, q.roomID, q.user.ID).Scan(&file, &name, &updated)
	if err != nil {
		return err
	}
	if rev := r.URL.Query().Get("revision"); rev != "" && rev != strconv.FormatInt(updated.UnixMicro(), 10) {
		return pgx.ErrNoRows
	}
	token, err := a.links.SignURL("gid://campfire/MessageFile/"+file, time.Time{})
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	return json.NewEncoder(w).Encode(map[string]string{"sgid": token, "label": "[" + name + "]"})
}
