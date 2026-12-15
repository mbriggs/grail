package web

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"grail/examples/campfire/chat"
	"grail/report"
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

func postParams(r *http.Request) (chat.Post, error) {
	if invalidScalars(r, "message[body]", "message[format]", "message[client_message_id]", "message[remove_attachment]") {
		return chat.Post{}, errMessageFields
	}
	p := chat.Post{
		Body:       r.PostForm.Get("message[body]"),
		Rich:       r.PostForm.Get("message[format]") == "html",
		ClientID:   r.PostForm.Get("message[client_message_id]"),
		RemoveFile: r.PostForm.Get("message[remove_attachment]") == "1",
	}
	var err error
	p.File, err = singleUpload(r, "message[attachment]", chat.MaxFileSize, chat.ErrFile)
	return p, err
}

// An unselected browser file input arrives as one empty text part.
// Count text and file parts together even though Go parses them separately.
func singleUpload(r *http.Request, key string, limit int64, invalid error) (*chat.Upload, error) {
	values := r.PostForm[key]
	if len(values) > 1 || len(values) == 1 && values[0] != "" {
		return nil, invalid
	}
	if r.MultipartForm == nil || len(r.MultipartForm.File[key]) == 0 {
		return nil, nil
	}
	files := r.MultipartForm.File[key]
	if len(values) != 0 || len(files) != 1 || files[0].Size > limit {
		return nil, invalid
	}
	file, err := files[0].Open()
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
	return &chat.Upload{Filename: files[0].Filename, Data: data}, nil
}

func (a *app) file(preview bool) func(http.ResponseWriter, *http.Request, messageRequest) error {
	return func(w http.ResponseWriter, r *http.Request, q messageRequest) error {
		f, err := q.user.Attachment(r.Context(), a.db, q.roomID, q.messageID, preview)
		if err != nil {
			return err
		}
		// Message URLs survive edits. Never send a replacement under the
		// filename of a picture still open in another viewer's room.
		if rev := r.URL.Query().Get("revision"); rev != "" && rev != strconv.FormatInt(f.UpdatedAt.UnixMicro(), 10) {
			http.NotFound(w, r)
			return nil
		}
		// Match Active Storage's default single-range limit. A multipart
		// request could otherwise force a separate database read per byte.
		if strings.Contains(strings.Join(r.Header.Values("Range"), ","), ",") {
			w.Header().Set("Content-Range", "bytes */"+strconv.FormatInt(f.Size, 10))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return nil
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		if preview {
			w.Header().Set("Content-Type", "image/png")
		} else {
			w.Header().Set("Content-Type", "application/octet-stream")
			if r.URL.Query().Has("revision") {
				var prefix [512]byte
				n, err := f.Read(prefix[:])
				if err != nil && !errors.Is(err, io.EOF) {
					return err
				}
				w.Header().Set("X-File-Type", http.DetectContentType(prefix[:n]))
			}
			w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": f.Filename}))
		}
		http.ServeContent(w, r, f.Filename, time.Time{}, f)
		// ServeContent ignores copy errors. Headers are committed, so abort
		// the transfer instead of appending an error page to the file.
		if f.Err != nil {
			if !errors.Is(f.Err, pgx.ErrNoRows) && r.Context().Err() == nil {
				report.Send(r.Context(), f.Err, report.Options{Source: "campfire.attachment", Unhandled: true})
			}
			panic(http.ErrAbortHandler)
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
