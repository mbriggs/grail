package web

import (
	"bytes"
	"io"
	"mime"
	"net/http"
	"strconv"
	"time"

	"grail/examples/campfire/chat"
	"grail/web"
)

func postParams(r *http.Request) (chat.Post, error) {
	p := chat.Post{
		Body:       r.PostForm.Get("message[body]"),
		Rich:       r.PostForm.Get("message[format]") == "html",
		ClientID:   r.PostForm.Get("message[client_message_id]"),
		RemoveFile: r.PostForm.Get("message[remove_attachment]") == "1",
	}
	if r.MultipartForm == nil {
		return p, nil
	}
	files := r.MultipartForm.File["message[attachment]"]
	if len(files) == 0 {
		return p, nil
	}
	if len(files) != 1 || files[0].Size > chat.MaxFileSize {
		return p, chat.ErrFile
	}
	file, err := files[0].Open()
	if err != nil {
		return p, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, chat.MaxFileSize+1))
	if err != nil {
		return p, err
	}
	p.File = &chat.Upload{Filename: files[0].Filename, Data: data}
	return p, nil
}

func (a *app) file(preview bool) func(http.ResponseWriter, *http.Request, chat.Session) {
	return func(w http.ResponseWriter, r *http.Request, s chat.Session) {
		roomID, err := web.ID(r)
		if err != nil {
			web.Failure(w, r, err)
			return
		}
		id, err := strconv.ParseInt(r.PathValue("message"), 10, 64)
		if err != nil || id <= 0 {
			http.NotFound(w, r)
			return
		}
		f, err := s.User.Attachment(r.Context(), a.db, roomID, id, preview)
		if err != nil {
			web.Failure(w, r, err)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		if preview {
			w.Header().Set("Content-Type", "image/png")
		} else {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": f.Filename}))
		}
		http.ServeContent(w, r, f.Filename, time.Time{}, bytes.NewReader(f.Data))
	}
}
