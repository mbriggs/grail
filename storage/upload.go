package storage

import (
	"encoding/binary"
	"errors"
	"io"
	"math"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"strings"
)

// Upload is an open, seekable file. The filename and declared type are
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

// ErrUploadTooLarge indicates that the source exceeded the spool limit.
var ErrUploadTooLarge = errors.New("storage: upload too large")

// SpoolUpload copies a stream into a private temporary file and rewinds it.
// A zero limit accepts only an empty stream. The caller closes the upload
// and retains ownership of src. Neither metadata field determines the path.
func SpoolUpload(src io.Reader, filename, declaredType string, maxBytes int64) (*Upload, error) {
	if src == nil || maxBytes < 0 {
		return nil, ErrInvalidUpload
	}
	f, err := os.CreateTemp("", "grail-upload-*")
	if err != nil {
		return nil, err
	}
	// Unlink before copying so cancellation and process exit leave no data.
	if removeErr := os.Remove(f.Name()); removeErr != nil {
		return nil, closeSpool(f, removeErr)
	}
	if maxBytes < math.MaxInt64 {
		src = io.LimitReader(src, maxBytes+1)
	}
	n, err := io.Copy(f, src)
	if err == nil && n > maxBytes {
		err = ErrUploadTooLarge
	}
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		return nil, closeSpool(f, err)
	}
	return &Upload{File: f, Filename: filename, DeclaredType: declaredType, Size: n}, nil
}

// Preserve the source error itself, including context.Canceled, unless
// closing the failed upload introduces another error.
func closeSpool(f *os.File, cause error) error {
	if err := f.Close(); err != nil {
		return errors.Join(cause, err)
	}
	return cause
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
		n, err := u.ReadAt(data, 0)
		if err != nil && !(errors.Is(err, io.EOF) && n == len(data)) {
			return "", err
		}
	}
	return mediaType(data, u.DeclaredType), nil
}

func mediaType(data []byte, hint string) string {
	if kind := stillType(data); kind != "" {
		return kind
	}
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
		return containerType(data, declared, detected)
	}
	return detected
}

func containerType(data []byte, declared, detected string) string {
	if len(data) >= 12 {
		switch string(data[4:12]) {
		case "ftypqt  ":
			return "video/quicktime"
		case "ftypM4A ":
			return "audio/mp4"
		case "ftypiso5":
			// WebKit records fragmented MP4 without an mp4* brand.
			// ISO5 alone does not distinguish audio from video.
			size := binary.BigEndian.Uint32(data)
			if declared == "audio/mp4" && size >= 16 && size%4 == 0 && uint64(size) <= uint64(len(data)) {
				return declared
			}
		}
	}
	return detected
}

// Look at the primary brand before DetectContentType checks MP4-compatible brands.
func stillType(data []byte) string {
	if len(data) < 4 {
		return ""
	}
	switch string(data[:4]) {
	case "II*\x00", "MM\x00*":
		return "image/tiff"
	}
	size := binary.BigEndian.Uint32(data)
	if size < 16 || size%4 != 0 || int64(size) > int64(len(data)) {
		return ""
	}
	switch string(data[4:12]) {
	case "ftypavif":
		return "image/avif"
	case "ftypheic", "ftypheix":
		return "image/heic"
	}
	return ""
}
