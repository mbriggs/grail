package storage

import (
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
)

// Upload is an open multipart file. The filename and declared type are
// supplied by the client. Never use either to grant access or choose a path.
type Upload struct {
	multipart.File
	Filename, DeclaredType string
	Size                   int64
}

// OpenUpload opens a file after authorization and size checks. Close it
// before the request ends. Opening does not read or copy the contents.
func OpenUpload(header *multipart.FileHeader) (*Upload, error) {
	if header == nil || header.Size < 0 {
		return nil, ErrInvalidUpload
	}
	file, err := header.Open()
	if err != nil {
		return nil, err
	}
	return &Upload{File: file, Filename: header.Filename, DeclaredType: header.Header.Get("Content-Type"), Size: header.Size}, nil
}

// MediaType identifies the first 512 bytes without moving the file offset.
// For shared audio/video containers the client's hint can select playback
// controls. The result cannot establish that inline display is safe.
func (u *Upload) MediaType() (string, error) {
	if u == nil || u.File == nil || u.Size < 0 {
		return "", ErrInvalidUpload
	}
	data := make([]byte, min(u.Size, 512))
	if len(data) > 0 {
		if _, err := u.ReadAt(data, 0); err != nil {
			return "", err
		}
	}
	return mediaType(data, u.DeclaredType), nil
}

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
