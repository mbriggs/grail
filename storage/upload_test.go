package storage

import (
	"bytes"
	"errors"
	"io"
	"math"
	"mime/multipart"
	"os"
	"testing"
	"testing/iotest"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testcases"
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
		defer func() {
			if cleanupErr := form.RemoveAll(); cleanupErr != nil {
				t.Error(cleanupErr)
			}
		}()
		h := form.File["file"][0]
		u, err := OpenUpload(h)
		if err != nil {
			t.Fatal(err)
		}
		defer testcases.Close(t, u)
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

func TestSpoolUpload(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	for _, limit := range []int64{0, 3, math.MaxInt64} {
		input := []byte("ID3")[:min(limit, 3)]
		f, err := SpoolUpload(bytes.NewReader(input), "../song", "audio/mpeg", limit)
		if err != nil {
			t.Fatal(err)
		}
		if f.Filename != "../song" || f.DeclaredType != "audio/mpeg" || f.Size != int64(len(input)) {
			t.Fatal("wrong metadata")
		}
		if b, err := io.ReadAll(f); err != nil || !bytes.Equal(b, input) {
			t.Fatal(b, err)
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		if files, err := os.ReadDir(os.TempDir()); err != nil || len(files) != 0 {
			t.Fatal(files, err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	input := bytes.NewBufferString("abcdef")
	if f, err := SpoolUpload(input, "", "", 2); f != nil || !errors.Is(err, ErrUploadTooLarge) || input.String() != "def" {
		t.Fatal(f, err, input)
	}
	broken := errors.New("source failed")
	if f, err := SpoolUpload(io.MultiReader(bytes.NewReader([]byte{1}), iotest.ErrReader(broken)), "", "", 10); f != nil || !errtree.Exact(err, broken) {
		t.Fatal(f, err)
	}
	if f, err := SpoolUpload(nil, "", "", 1); f != nil || !errors.Is(err, ErrInvalidUpload) {
		t.Fatal(f, err)
	}
	if files, err := os.ReadDir(os.TempDir()); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
	closed, err := os.CreateTemp(t.TempDir(), "closed")
	if err != nil {
		t.Fatal(err)
	}
	testcases.Close(t, closed)
	if failure := closeSpool(closed, broken); !errors.Is(failure, broken) || !errors.Is(failure, os.ErrClosed) {
		t.Fatal("expected both read and close failures", failure)
	}
}

func TestStillMediaType(t *testing.T) {
	for header, want := range map[string]string{
		"II*\x00": "image/tiff",
		"MM\x00*": "image/tiff",
		"\x00\x00\x00\x10ftypavif\x00\x00\x00\x00": "image/avif",
		"\x00\x00\x00\x10ftypheic\x00\x00\x00\x00": "image/heic",
		"\x00\x00\x00\x10ftypheix\x00\x00\x00\x00": "image/heic",
		"\x00\x00\x00\x20ftypheic\x00\x00\x00\x00": "application/octet-stream",
		"\x00\x00\x00\x10ftypmif1\x00\x00\x00\x00": "application/octet-stream",
		"plain": "text/plain",
	} {
		if got := mediaType([]byte(header), "image/avif"); got != want {
			t.Errorf("%q: got %s, want %s", header, got, want)
		}
	}
}

func TestMediaContainerBrands(t *testing.T) {
	const unknown = "application/octet-stream"
	for _, tc := range []struct{ data, hint, want string }{
		{"\x00\x00\x00\x10ftypqt  \x00\x00\x00\x00", "", "video/quicktime"},
		{"\x00\x00\x00\x10ftypM4A \x00\x00\x00\x00", "", "audio/mp4"},
		{"\x00\x00\x00\x10ftypiso5\x00\x00\x00\x00", "audio/mp4; codecs=mp4a", "audio/mp4"},
		{"\x00\x00\x00\x10ftypiso5\x00\x00\x00\x00", "", unknown},
		{"\x00\x00\x00\x14ftypiso5\x00\x00\x00\x00", "audio/mp4", unknown},
		{"\x00\x00\x00\x0cftypiso5", "audio/mp4", unknown},
		{"\x00\x00\x00\x11ftypiso5\x00\x00\x00\x00\x00", "audio/mp4", unknown},
	} {
		if got := mediaType([]byte(tc.data), tc.hint); got != tc.want {
			t.Errorf("%q with %q: got %s want %s", tc.data, tc.hint, got, tc.want)
		}
	}
}

type eofUploadFile struct{ *bytes.Reader }

func (eofUploadFile) Close() error { return nil }
func (f eofUploadFile) ReadAt(p []byte, off int64) (int, error) {
	n, err := f.Reader.ReadAt(p, off)
	if n == len(p) {
		err = io.EOF
	}
	return n, err
}
func TestMediaTypeFullReadWithEOF(t *testing.T) {
	u := Upload{File: eofUploadFile{bytes.NewReader([]byte("hello"))}, Size: 5}
	got, err := u.MediaType()
	if err != nil || got != "text/plain" {
		t.Fatalf("type=%q err=%v", got, err)
	}
}
