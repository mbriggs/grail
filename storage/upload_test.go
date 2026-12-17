package storage

import (
	"bytes"
	"errors"
	"io"
	"mime/multipart"
	"testing"
)

func TestOpenUpload(t *testing.T) {
	for _, h := range []*multipart.FileHeader{nil, {Size: -1}} {
		if _, err := OpenUpload(h); !errors.Is(err, ErrInvalidUpload) {
			t.Fatal(err)
		}
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "song.mp3")
	if err != nil {
		t.Fatal(err)
	}
	data := append([]byte("ID3"), make([]byte, 4096)...)
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	for _, memory := range []int64{0, 8192} {
		form, err := multipart.NewReader(bytes.NewReader(body.Bytes()), writer.Boundary()).ReadForm(memory)
		if err != nil {
			t.Fatal(err)
		}
		defer form.RemoveAll()
		h := form.File["file"][0]
		u, err := OpenUpload(h)
		if err != nil {
			t.Fatal(err)
		}
		defer u.Close()
		if u.Filename != "song.mp3" || u.Size != int64(len(data)) || u.DeclaredType != "application/octet-stream" {
			t.Fatal(u)
		}
		if _, err := u.Seek(1, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		if kind, err := u.MediaType(); err != nil || kind != "audio/mpeg" {
			t.Fatal(kind, err)
		}
		if got, err := io.ReadAll(u); err != nil || !bytes.Equal(got, data[1:]) {
			t.Fatal(len(got), err)
		}
	}
}
