package web

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
)

// The time to send an upload has nothing to do with the work after it, however the last
// bytes arrive.
func TestWorkAfterUpload(t *testing.T) {
	const allowed = 300 * time.Millisecond
	outlives := func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			w.WriteHeader(http.StatusTeapot)
		case <-time.After(3 * allowed):
			w.WriteHeader(http.StatusNoContent)
		}
	}
	forms := FormProtection{MaxMultipartBytes: 1 << 20, UploadTime: allowed}.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			testcases.WriteString(t, w, Token(r))
			return
		}
		outlives(w, r)
	}))
	received := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			return
		}
		if err := receive(w, r, ReceiveOptions{MaxBytes: 1 << 20, Time: allowed}); err != nil {
			t.Error(err)
		}
		outlives(w, r)
	})
	for name, handler := range map[string]http.Handler{"form": forms, "receive": received} {
		for _, size := range []int{10, 20_000} {
			for _, chunked := range []bool{false, true} {
				t.Run(name+" "+strconv.Itoa(size)+" chunked "+strconv.FormatBool(chunked), func(t *testing.T) {
					t.Parallel()
					if status := sendForm(t, handler, size, chunked); status != http.StatusNoContent {
						t.Fatalf("status %d: the work was canceled", status)
					}
				})
			}
		}
	}
}

func sendForm(t *testing.T, handler http.Handler, size int, chunked bool) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	server := httptest.NewUnstartedServer(handler)
	server.Config.ReadTimeout, server.Config.WriteTimeout = 10*time.Second, 10*time.Second
	server.Config.BaseContext = func(net.Listener) context.Context { return ctx }
	server.Start()
	defer server.Close()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar, Transport: &http.Transport{DisableKeepAlives: true}}
	do := func(method string, body io.Reader, kind string) (int, string) {
		t.Helper()
		r, requestErr := http.NewRequestWithContext(ctx, method, server.URL, body)
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		r.Header.Set("Content-Type", kind)
		res, sendErr := client.Do(r) //nolint:bodyclose // testcases.Close closes it below.
		if sendErr != nil {
			t.Fatal(sendErr)
		}
		defer testcases.Close(t, res.Body)
		text, readErr := io.ReadAll(res.Body)
		if readErr != nil {
			t.Fatal(readErr)
		}
		return res.StatusCode, string(text)
	}
	_, token := do("GET", nil, "")
	var form bytes.Buffer
	parts := multipart.NewWriter(&form)
	if err = parts.WriteField("authenticity_token", token); err != nil {
		t.Fatal(err)
	}
	file, err := parts.CreateFormFile("photo", "a.png")
	if err != nil {
		t.Fatal(err)
	}
	testcases.WriteString(t, file, string(make([]byte, size)))
	if err = parts.Close(); err != nil {
		t.Fatal(err)
	}
	var body io.Reader = &form
	if chunked {
		body = io.MultiReader(&form) // The client can't tell its length.
	}
	status, _ := do("POST", body, parts.FormDataContentType())
	return status
}
