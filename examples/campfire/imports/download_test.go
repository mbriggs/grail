package imports

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/report"
)

type downloadTransport func(*http.Request) (*http.Response, error)

func (f downloadTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDownload(t *testing.T) {
	for _, tc := range []struct {
		name, kind string
		redirects  int
		size       int64
		want       bool
	}{
		{"notes.txt", "text/plain", 5, -1, true},
		{"notes.txt", "text/plain", 6, 7, false},
		{"login.txt", "text/html; charset=utf-8", 0, 7, false},
		{"site.HTML", "text/html", 0, 7, true},
		{"large.txt", "text/plain", 0, 8, false},
		{"stream.txt", "text/plain", 0, -1, false},
	} {
		hops := 0
		tr := downloadTransport(func(r *http.Request) (*http.Response, error) {
			if r.Referer() != "" {
				t.Fatal("leaked referrer")
			}
			if _, ok := r.Context().Deadline(); !ok {
				t.Fatal("missing deadline")
			}
			body := "Ship it"
			if tc.name == "stream.txt" {
				body += "!"
			}
			res := &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), ContentLength: tc.size, Header: http.Header{"Content-Type": {tc.kind}}}
			if hops < tc.redirects {
				res.StatusCode = 302
				res.Header.Set("Location", "/stored")
			}
			if hops > 0 && r.URL.Path != "/stored" {
				t.Fatal("bad redirect")
			}
			hops++
			return res, nil
		})
		file, downloadErr := download(t.Context(), tr, File{tc.name, "https://example.org/file?private=token"}, 7)
		if (file != nil) != tc.want || downloadErr != nil {
			t.Fatalf("%+v", tc)
		}
		if file != nil {
			data, err := io.ReadAll(file)
			testcases.Close(t, file)
			if err != nil || string(data) != "Ship it" {
				t.Fatal(err)
			}
		}
	}
	for _, url := range []string{"http://127.0.0.1/file", "file:///tmp/file", "not a url", ""} {
		if file, err := (Plan{Source: "slack"}).Download(t.Context(), "", File{"notes", url}, 7); file != nil || err != nil {
			t.Fatal(url, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := (Plan{Source: "slack"}).Download(ctx, "", File{"notes", "https://example.org"}, 7); !errtree.Exact(err, context.Canceled) {
		t.Fatal(err)
	}
}

type failedDownloadClose struct{ io.Reader }

func (failedDownloadClose) Close() error { return errors.New("private download URL") }

func TestDownloadClose(t *testing.T) {
	var events []report.Event
	ctx := report.WithSubscriber(t.Context(), "close", func(_ context.Context, event report.Event) {
		events = append(events, event)
	})
	open := func() (io.ReadCloser, error) {
		return failedDownloadClose{strings.NewReader("complete")}, nil
	}
	plan := Plan{Source: "discord", files: archive{"asset": {size: 8, open: open}}}
	local, err := plan.Download(ctx, "channel.json", File{"photo", "asset"}, 8)
	if err != nil || local == nil {
		t.Fatal("lost bundled attachment", err)
	}
	defer testcases.Close(t, local)
	tr := downloadTransport(func(*http.Request) (*http.Response, error) {
		body, openErr := open()
		return &http.Response{StatusCode: 200, ContentLength: 8, Body: body}, openErr
	})
	remoteFile, err := download(ctx, tr, File{"photo", "https://example.org/private"}, 8)
	if err != nil || remoteFile == nil {
		t.Fatal("lost remote attachment")
	}
	defer testcases.Close(t, remoteFile)
	if local.Size != 8 || remoteFile.Size != 8 || len(events) != 2 {
		t.Fatal(local.Size, remoteFile.Size, events)
	}
	for i, want := range []string{"closing bundled attachment", "closing remote attachment"} {
		if events[i].Source != "campfire.import" || events[i].Err.Error() != want {
			t.Fatal(events[i])
		}
	}
}

func TestDroppedDownload(t *testing.T) {
	tr := downloadTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, ContentLength: 7, Body: io.NopCloser(io.MultiReader(strings.NewReader("Ship"), iotest.ErrReader(io.ErrUnexpectedEOF)))}, nil
	})
	file, err := download(t.Context(), tr, File{"notes.txt", "https://example.org"}, 7)
	if file != nil {
		testcases.Close(t, file)
		t.Fatal("kept incomplete file")
	}
	if err != ErrUnavailable { //nolint:errorlint // The bare error, which has no URL.
		t.Fatal(err)
	}
}

// Only a server that may recover is worth another try, and nothing says where it is.
func TestUnavailableDownload(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		err    error
		want   error
	}{
		{"busy", 429, nil, ErrUnavailable},
		{"down", 503, nil, ErrUnavailable},
		{"deleted", 404, nil, nil},
		{"private", 403, nil, nil},
		{"refused", 0, &net.OpError{Op: "dial", Err: errors.New("refused")}, ErrUnavailable},
		{"slow", 0, context.DeadlineExceeded, ErrUnavailable},
		{"no such host", 0, &net.DNSError{IsNotFound: true}, nil},
	} {
		tr := downloadTransport(func(*http.Request) (*http.Response, error) {
			if tc.err != nil {
				return nil, tc.err
			}
			return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader("Ship it"))}, nil
		})
		file, err := download(t.Context(), tr, File{"notes.txt", "https://example.org/?token=secret"}, 7)
		if file != nil || err != tc.want { //nolint:errorlint // As above.
			t.Errorf("%s: %v, want %v", tc.name, err, tc.want)
		}
	}
}

// A full disk isn't the server's fault. The import has to stop, or it loses every file.
func TestDownloadWithoutSpace(t *testing.T) {
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "missing"))
	tr := downloadTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("Ship it"))}, nil
	})
	if file, err := download(t.Context(), tr, File{"notes.txt", "https://example.org"}, 7); file != nil || !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(file, err)
	}
}

// net/http has its own copy of this error, so only a real server shows that we know it.
func TestResetDownload(t *testing.T) {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler)
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	client := server.Client().Transport
	tr := downloadTransport(func(r *http.Request) (*http.Response, error) {
		r.URL.Host = server.Listener.Addr().String()
		return client.RoundTrip(r)
	})
	file, err := download(t.Context(), tr, File{"notes.txt", "https://example.org"}, 7)
	if file != nil || err != ErrUnavailable { //nolint:errorlint // The bare error.
		t.Fatal(file, err)
	}
}

type fullDisk struct{}

func (fullDisk) Write([]byte) (int, error) { return 0, syscall.ENOSPC }

// The last bytes can arrive together with the server's failure, and not fit on the disk.
func TestFullDiskBesideDroppedDownload(t *testing.T) {
	body := remoteBody{iotest.DataErrReader(io.MultiReader(strings.NewReader("Ship"), iotest.ErrReader(io.ErrUnexpectedEOF)))}
	if _, err := io.Copy(fullDisk{}, body); !errors.Is(spoolError(err), syscall.ENOSPC) {
		t.Error(err)
	}
	if err := spoolError(errors.Join(errRemote, syscall.EIO)); !errors.Is(err, syscall.EIO) {
		t.Error("lost the failure to close:", err)
	}
	if err := spoolError(errRemote); err != ErrUnavailable { //nolint:errorlint // The bare error.
		t.Error(err)
	}
}

func BenchmarkBundledAttachment(b *testing.B) {
	data := strings.Repeat("x", 8<<20)
	plan := Plan{Source: "discord", files: archive{"photo": {size: uint64(len(data)), open: func() (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(data)), nil
	}}}}
	b.ReportAllocs()
	for b.Loop() {
		f, err := plan.Download(b.Context(), "channel.json", File{"photo", "photo"}, 0)
		if err != nil || f == nil || f.Size != int64(len(data)) {
			b.Fatal("missing upload", err)
		}
		testcases.Close(b, f)
	}
}

func TestBundledAttachment(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rest := strings.NewReader("second")
	plan := Plan{Source: "discord", files: archive{
		"cancel": {size: 11, open: func() (io.ReadCloser, error) {
			return io.NopCloser(io.MultiReader(io.TeeReader(strings.NewReader("first"), cancelWriter(cancel)), rest)), nil
		}},
		"damaged": {size: 7, open: func() (io.ReadCloser, error) {
			return io.NopCloser(io.MultiReader(strings.NewReader("Ship"), iotest.ErrReader(io.ErrUnexpectedEOF))), nil
		}},
		"understated": {size: 1, open: func() (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader("Ship it!")), nil
		}},
	}}
	for _, ref := range []string{"damaged", "understated"} {
		if f, err := plan.Download(ctx, "channel.json", File{"notes", ref}, 7); f != nil || err != nil {
			t.Fatalf("%s: %v, %v", ref, f, err)
		}
	}
	if f, err := plan.Download(ctx, "channel.json", File{"notes", "cancel"}, 0); f != nil || !errtree.Exact(err, context.Canceled) || rest.Len() != 6 {
		t.Fatalf("canceled copy: %v, %v, %d bytes left", f, err, rest.Len())
	}
}

type cancelWriter func()

func (cancel cancelWriter) Write(p []byte) (int, error) {
	cancel()
	return len(p), nil
}
