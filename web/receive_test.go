package web

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/report"
)

type receiving struct {
	Controller
	slots  *UploadLimit
	opts   ReceiveOptions
	during func(done func())
	keep   bool // Leaves the release to Grail.
}

func (c *receiving) Create(context.Context) (Response, error) {
	done, err := ReceiveUpload(c, c.slots, c.opts)
	if err != nil {
		return nil, err
	}
	if !c.keep {
		defer done()
	}
	if c.during != nil {
		c.during(done)
	}
	file, err := OpenFile(c.Request, "image", 2<<20)
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(file)
	if err = errors.Join(err, file.Close()); err != nil {
		return nil, err
	}
	return RenderText(string(data[:min(len(data), 5)]), 200), nil
}

func receiver(c receiving) http.Handler {
	mux := http.NewServeMux()
	NewRoutes(mux).Resources("pictures", "id", BindActions(c, Methods[*receiving]{Create: (*receiving).Create}))
	return mux
}

func picture(t *testing.T, size int) *http.Request {
	t.Helper()
	const edge = "edge"
	body := "--" + edge + "\r\nContent-Disposition: form-data; name=\"image\"; filename=\"a.png\"\r\n\r\n" + strings.Repeat("x", size) + "\r\n--" + edge + "--\r\n"
	r := httptest.NewRequestWithContext(t.Context(), "POST", "/pictures", strings.NewReader(body))
	r.Header.Set("Content-Type", "multipart/form-data; boundary="+edge)
	return r
}

func sent(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestReceiveUpload(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	slots := NewUploadLimit(1)
	spooled := func() int {
		files, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		return len(files)
	}
	free := func(when string) {
		t.Helper()
		release, busy := slots.Try()
		if busy != nil || spooled() != 0 {
			t.Fatal(when, "kept a place or a file")
		}
		release()
	}
	c := receiving{slots: slots, opts: ReceiveOptions{MaxBytes: 3 << 20, PerIP: 1, Time: time.Minute}}
	c.during = func(func()) {
		if spooled() != 1 {
			t.Error("a large file isn't on disk")
		}
		if w := sent(receiver(c), picture(t, 5)); w.Code != 503 || w.Header().Get("Retry-After") != "1" {
			t.Error("second upload", w.Code, w.Header())
		}
	}
	if w := sent(receiver(c), picture(t, 1<<20+1<<19)); w.Code != 200 || w.Body.String() != "xxxxx" {
		t.Fatal(w.Code, w.Body)
	}
	free("success")
	c.keep, c.during = true, nil
	sent(receiver(c), picture(t, 1<<20+1<<19))
	free("a forgotten done")
	// An early done, then Grail's own, must not free a place twice.
	c.during = func(done func()) { done(); done() }
	sent(receiver(c), picture(t, 1<<20+1<<19))
	free("done twice")
	c.during = func(func()) { panic("stop") }
	func() {
		defer func() { _ = recover() }()
		sent(receiver(c), picture(t, 5))
	}()
	free("a panic")

	c.during = nil
	unknown := picture(t, 3<<20)
	unknown.ContentLength = -1
	cut := picture(t, 5)
	cut.Body = io.NopCloser(io.LimitReader(cut.Body, 90))
	read := picture(t, 5)
	if err := read.ParseMultipartForm(1 << 20); err != nil {
		t.Fatal(err)
	}
	nowhere := picture(t, 5)
	nowhere.RemoteAddr = "@"
	for name, tc := range map[string]struct {
		r    *http.Request
		want int
	}{
		"declared size": {picture(t, 3<<20), 413}, "size on arrival": {unknown, 413}, "file size": {picture(t, 2<<20+1), 413},
		"cut off": {cut, 400}, "not a form": {httptest.NewRequestWithContext(t.Context(), "POST", "/pictures", http.NoBody), 400},
		"already read": {read, 500}, "no address": {nowhere, 500},
	} {
		if w := sent(receiver(c), tc.r); w.Code != tc.want {
			t.Error(name, w.Code)
		}
		free(name)
	}
	t.Setenv("TMPDIR", dir+"/missing")
	if w := sent(receiver(c), picture(t, 1<<20+1<<19)); w.Code != 500 {
		t.Error("no temporary folder", w.Code)
	}
	for name, broken := range map[string]receiving{
		"limit": {opts: c.opts}, "unmade limit": {slots: &UploadLimit{}, opts: c.opts}, "size": {slots: slots}, "time": {slots: slots, opts: ReceiveOptions{MaxBytes: 1, Time: -1}},
	} {
		if w := sent(receiver(broken), picture(t, 5)); w.Code != 500 {
			t.Error(name, w.Code)
		}
	}
	if _, err := ReceiveUpload(&c, slots, c.opts); err == nil {
		t.Error("accepted a controller without a request")
	}
}

func TestReceiveUploadCleanupFailure(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	var reports []error
	ctx := report.WithSubscriber(t.Context(), "capture", func(_ context.Context, e report.Event) {
		reports = append(reports, e.Err)
	})
	slots := NewUploadLimit(1)
	c := receiving{slots: slots, opts: ReceiveOptions{MaxBytes: 2 << 20}}
	var spooled string
	c.during = func(done func()) {
		// Replace the file with a folder that isn't empty, so removing it fails
		// even for a test runner that can override permissions.
		files, err := os.ReadDir(dir)
		if err != nil || len(files) != 1 {
			t.Fatal("expected one spooled upload", files, err)
		}
		spooled = filepath.Join(dir, files[0].Name())
		if err := errors.Join(os.Remove(spooled), os.Mkdir(spooled, 0o700), os.WriteFile(filepath.Join(spooled, "marker"), nil, 0o600)); err != nil {
			t.Fatal(err)
		}
		done()
	}
	sent(receiver(c), picture(t, 1<<20+1<<19).WithContext(ctx))
	found := 0
	for _, err := range reports {
		if pathErr, ok := errors.AsType[*os.PathError](err); ok && pathErr.Path == spooled && pathErr.Op != "read" {
			found++
		}
	}
	if found != 1 {
		t.Errorf("cleanup reports %v", reports)
	}
	if release, busy := slots.Try(); busy != nil {
		t.Error("a failed cleanup kept the place")
	} else {
		release()
	}
}

func TestReceiveUploadPerIP(t *testing.T) {
	t.Parallel()
	limit := NewUploadLimit(3)
	from := func(address string) *http.Request {
		return &http.Request{RemoteAddr: address}
	}
	leave, err := limit.enter(from("[2001:db8:1:2::1]:80"), 1)
	if err != nil {
		t.Fatal(err)
	}
	// One home has a whole /64 network.
	if _, err = limit.enter(from("[2001:db8:1:2:ffff::9]:80"), 1); throttled(err) == nil {
		t.Error("same network", err)
	}
	for _, other := range []string{"[2001:db8:1:3::1]:80", "192.0.2.1:80"} {
		next, enterErr := limit.enter(from(other), 1)
		if enterErr != nil {
			t.Fatal(other, enterErr)
		}
		defer next()
	}
	if _, err = limit.enter(from("192.0.2.2:80"), 1); throttled(err) == nil {
		t.Error("no place left", err)
	}
	if _, err = limit.enter(from("192.0.2.2:80"), 0); throttled(err) == nil {
		t.Error("no place left without PerIP", err)
	}
	leave()
	if leave, err = limit.enter(from("[2001:db8:1:2::1]:80"), 1); err != nil {
		t.Fatal(err)
	}
	leave()
}

type onePipe struct {
	conn chan net.Conn
	done chan struct{}
}

func (p onePipe) Accept() (net.Conn, error) {
	select {
	case c := <-p.conn:
		return c, nil
	case <-p.done:
		return nil, net.ErrClosed
	}
}
func (p onePipe) Close() error   { close(p.done); return nil }
func (p onePipe) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }

// The clock in here is synctest's, so minutes pass at once.
func TestReceiveUploadTime(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		pause time.Duration // Between each of ten parts.
		time  time.Duration
		work  time.Duration // After the file has arrived.
		want  string
	}{
		{"slow phone", 25 * time.Second, 10 * time.Minute, 0, "200"},
		{"work after the time ends", 25 * time.Second, 260 * time.Second, 20 * time.Second, "200"},
		{"long work", time.Second, 10 * time.Minute, 90 * time.Second, "200"},
		{"work too long to answer", time.Second, 10 * time.Minute, 3 * time.Minute, ""}, // It still finishes.
		{"silent sender", 31 * time.Second, 10 * time.Minute, 0, "400"},
		{"too slow in all", 25 * time.Second, time.Minute, 0, "400"},
		{"server's own time", 25 * time.Second, 0, 0, "400"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				alive := true
				c := receiving{slots: NewUploadLimit(1), opts: ReceiveOptions{MaxBytes: 1 << 20, Time: tc.time}}
				request := make(chan *http.Request, 1)
				c.during = func(func()) {
					time.Sleep(tc.work)
					alive = (<-request).Context().Err() == nil
				}
				routes := receiver(c)
				client, conn := net.Pipe()
				pipe := onePipe{make(chan net.Conn, 1), make(chan struct{})}
				pipe.conn <- conn
				server := &http.Server{ReadHeaderTimeout: time.Second, ReadTimeout: serverTimeout, WriteTimeout: 2 * time.Minute, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					request <- r
					routes.ServeHTTP(w, r)
				})}
				ended := make(chan error, 1)
				go func() { ended <- server.Serve(pipe) }()
				var raw bytes.Buffer
				r := picture(t, 1000)
				r.Header.Set("Connection", "close")
				if err := r.Write(&raw); err != nil {
					t.Fatal(err)
				}
				head := bytes.Index(raw.Bytes(), []byte("\r\n\r\n")) + 4
				written := make(chan struct{})
				go func() {
					defer close(written)
					if _, err := client.Write(raw.Next(head)); err != nil {
						return
					}
					for raw.Len() > 0 {
						time.Sleep(tc.pause)
						if _, err := client.Write(raw.Next(120)); err != nil {
							return // The server gave up.
						}
					}
				}()
				answer, err := io.ReadAll(client)
				status := ""
				if len(answer) > 12 {
					status = string(answer[9:12])
				}
				if err != nil || status != tc.want || !alive {
					t.Errorf("%q, %v, alive %v", answer, err, alive)
				}
				testcases.Close(t, client)
				<-written
				if err = server.Close(); err != nil {
					t.Error(err)
				}
				if err = <-ended; !errors.Is(err, http.ErrServerClosed) {
					t.Error(err)
				}
			})
		})
	}
}

type deadlines struct {
	*httptest.ResponseRecorder
	write time.Time
}

func (d *deadlines) SetReadDeadline(time.Time) error    { return nil }
func (d *deadlines) SetWriteDeadline(t time.Time) error { d.write = t; return nil }

// A client that reads the answer slowly must not get the upload's time for it.
func TestReceiveUploadRestoresDeadline(t *testing.T) {
	t.Parallel()
	for _, allowed := range []time.Duration{time.Minute, 0} {
		w := &deadlines{ResponseRecorder: httptest.NewRecorder()}
		r := picture(t, 5)
		r = r.WithContext(context.WithValue(r.Context(), http.ServerContextKey, &http.Server{ReadHeaderTimeout: time.Second, WriteTimeout: allowed}))
		c := receiving{slots: NewUploadLimit(1), opts: ReceiveOptions{MaxBytes: 1 << 20, Time: time.Hour}}
		receiver(c).ServeHTTP(w, r)
		latest := time.Now().Add(allowed)
		if w.Code != 200 || w.write.After(latest) || w.write.IsZero() != (allowed == 0) {
			t.Error(allowed, w.Code, w.write)
		}
	}
}

func TestOpenFile(t *testing.T) {
	t.Parallel()
	form := func(body, kind string) *http.Request {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/", strings.NewReader(body))
		r.Header.Set("Content-Type", kind)
		return r
	}
	parsed := picture(t, 5)
	if err := parsed.ParseMultipartForm(1 << 20); err != nil {
		t.Fatal(err)
	}
	plain := form("image=", "application/x-www-form-urlencoded")
	text := form("image=a.png", "application/x-www-form-urlencoded")
	for _, r := range []*http.Request{plain, text} {
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		r     *http.Request
		field string
		max   int64
		want  int
	}{
		"exact size": {parsed, "image", 5, 0}, "too large": {parsed, "image", 4, 413}, "another field": {parsed, "photo", 5, 400},
		"left empty": {plain, "image", 5, 400}, "text": {text, "image", 5, 400}, "no limit": {parsed, "image", 0, 500}, "not read yet": {picture(t, 5), "image", 5, 500},
	} {
		file, err := OpenFile(tc.r, tc.field, tc.max)
		if ErrorStatus(err) != tc.want {
			t.Error(name, err)
		}
		if err == nil {
			testcases.Close(t, file)
		}
	}
	if _, err := OpenFile(parsed, "photo", 5); !errors.Is(err, ErrNoFile) {
		t.Error(err)
	}
	if _, err := OpenFile(text, "image", 5); errors.Is(err, ErrNoFile) {
		t.Error("text counts as no file")
	}
}
