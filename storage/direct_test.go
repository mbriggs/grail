package storage_test

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/storage"
)

// The reservation must survive JSON, the browser header boundary and HTTP
// parsing without changing the signed metadata or admitting a second field.
func FuzzDirectUpload(f *testing.F) {
	for _, media := range []string{"image/png", " image/png ", "text/plain; charset=utf-8", "text/plain; v=\"茶\"", "text/plain\r\nInjected: x"} {
		f.Add(media, "Tea", int64(3), "")
	}
	f.Add("image/png", "Tea", int64(3), "\n")
	f.Add("image/png", "Tea", int64(129), "")
	f.Fuzz(func(t *testing.T, media, body string, size int64, extra string) {
		sum := sha256.Sum256([]byte(body))
		checksum := "sha256:" + base64.StdEncoding.EncodeToString(sum[:])
		req, err := json.Marshal(map[string]any{"blob": map[string]any{
			"filename": "private/tea.png", "content_type": media, "checksum": checksum + extra, "byte_size": size,
		}})
		if err != nil {
			t.Fatal(err)
		}
		u, err := storage.ParseDirectUpload(req, 128)
		if err != nil {
			if media == "image/png" && size > 0 && size <= 128 && extra == "" {
				t.Fatal("rejected valid metadata", err)
			}
			return
		}
		if extra != "" || size < 1 || size > 128 || u.Size != size || u.Digest != sum || u.Media != media {
			t.Fatal("changed or invalid grant", u)
		}
		grant, err := json.Marshal(u)
		if err != nil || u.Filename != "private-tea.png" || bytes.Contains(grant, []byte("private")) {
			t.Fatal("display filename must stay outside the PUT grant", u, string(grant), err)
		}
		w := httptest.NewRecorder()
		if respondErr := u.Respond(w, "attach", "/put"); respondErr != nil {
			t.Fatal(respondErr)
		}
		var reply struct {
			Direct struct{ Headers map[string]string } `json:"direct_upload"`
		}
		if decodeErr := json.Unmarshal(w.Body.Bytes(), &reply); decodeErr != nil {
			t.Fatal(decodeErr)
		}
		value := reply.Direct.Headers["Content-Type"]
		for _, c := range value {
			if c > 255 {
				t.Fatal("XMLHttpRequest cannot encode header", value)
			}
		}
		r, err := http.NewRequestWithContext(t.Context(), "PUT", "https://shop.test/put", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Content-Type", value)
		var wire bytes.Buffer
		if writeErr := r.Write(&wire); writeErr != nil {
			t.Fatal(writeErr)
		}
		put, err := http.ReadRequest(bufio.NewReader(&wire))
		if err != nil {
			t.Fatal(err)
		}
		defer testcases.Close(t, put.Body)
		if put.Header.Get("Content-Type") != media || u.Accepts(put) != (size == int64(len(body))) {
			t.Fatalf("media %q changed on wire: %v", media, put.Header)
		}
	})
}
