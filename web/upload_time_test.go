package web

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/cookiejar"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
)

// A file that arrives slower than the server's timeout gets through only with UploadTime
// and a valid token.
func TestUploadTime(t *testing.T) {
	t.Parallel()
	const pause = 600 * time.Millisecond
	for _, tc := range []struct {
		name  string
		limit time.Duration
		token bool
		want  int
	}{{"allowed", 10 * time.Second, true, 204}, {"server timeout", 0, true, 0}, {"stranger", 10 * time.Second, false, 0}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if status := uploadSlowly(t, tc.limit, tc.token, pause); status == 204 != (tc.want == 204) {
				t.Errorf("status %d, want %d", status, tc.want)
			}
		})
	}
}

func uploadSlowly(t *testing.T, limit time.Duration, valid bool, pause time.Duration) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	listener, err := new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	forms := FormProtection{MaxMultipartBytes: 1 << 20, UploadTime: limit}
	server := &http.Server{
		ReadHeaderTimeout: time.Second, ReadTimeout: pause / 2, WriteTimeout: pause / 2,
		Handler: forms.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				testcases.WriteString(t, w, Token(r))
				return
			}
			w.WriteHeader(204)
		})),
	}
	done := make(chan error, 1)
	stop, end := context.WithCancel(ctx)
	go func() { done <- serve(stop, server, listener) }()
	defer func() {
		end()
		if serveErr := <-done; serveErr != nil {
			t.Error(serveErr)
		}
	}()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar}
	url := "http://" + listener.Addr().String() + "/"
	send := func(method string, body io.Reader, kind string) (int, string) {
		t.Helper()
		r, requestErr := http.NewRequestWithContext(ctx, method, url, body)
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		r.Header.Set("Content-Type", kind)
		resp, sendErr := client.Do(r) //nolint:bodyclose // testcases.Close closes it below.
		if sendErr != nil {
			return 0, ""
		}
		defer testcases.Close(t, resp.Body)
		text, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			t.Fatal(readErr)
		}
		return resp.StatusCode, string(text)
	}
	_, token := send("GET", nil, "")
	if !valid {
		token = "wrong"
	}
	var form bytes.Buffer
	parts := multipart.NewWriter(&form)
	if err = parts.WriteField("authenticity_token", token); err != nil {
		t.Fatal(err)
	}
	file, err := parts.CreateFormFile("photo", "a.png")
	if err != nil {
		t.Fatal(err)
	}
	testcases.WriteString(t, file, "first half")
	head := bytes.Clone(form.Bytes())
	form.Reset()
	testcases.WriteString(t, file, "second half")
	if err = parts.Close(); err != nil {
		t.Fatal(err)
	}
	status, _ := send("POST", io.MultiReader(bytes.NewReader(head), &later{Reader: &form, wait: pause}), parts.FormDataContentType())
	return status
}

type later struct {
	io.Reader
	wait time.Duration
}

func (l *later) Read(b []byte) (int, error) {
	time.Sleep(l.wait)
	l.wait = 0
	return l.Reader.Read(b)
}
