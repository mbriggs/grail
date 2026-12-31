package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"mime"
	"mime/multipart"
	"net/http"
	"sync"
	"time"
)

var (
	// ErrNoFile is OpenFile's error for a field left empty. ErrorStatus gives it a 400.
	ErrNoFile      = errors.New("web: no file was sent")
	errInvalidForm = errors.New("web: the upload isn't a complete multipart form")
)

// uploadIdle is how long a sender can stay silent. There is no minimum speed, so a slow
// phone that keeps sending gets all of ReceiveOptions.Time.
const uploadIdle = 30 * time.Second

// ReceiveOptions bound one upload. MaxBytes covers the whole request.
type ReceiveOptions struct {
	MaxBytes int64
	// Time replaces the server's time for a request to arrive. A sender that is silent
	// for 30 seconds is still cut off. Zero keeps the server's time.
	Time time.Duration
	// PerIP is how many uploads one address can have under way. An IPv6 address
	// counts as its /64 network, which usually has one owner. Zero sets no limit.
	PerIP int
}

// ReceiveUpload reads a multipart form in an action outside FormProtection, which does
// this for browser forms. Authorize the request first, and give pages on other sites
// access with App.CORS.
//
//	done, err := web.ReceiveUpload(c, c.Uploads, web.ReceiveOptions{MaxBytes: 26 << 20, Time: 10 * time.Minute, PerIP: 4})
//	if err != nil {
//		return nil, err
//	}
//	defer done()
//	file, err := web.OpenFile(c.Request, "image", 25<<20)
//
// It never waits for a place. Return its error: a ThrottleError with a 503 if there is
// none, a 413 for too many bytes and a 400 for a broken form. done removes the
// temporary files and frees the place. Call it early if slow work follows. Grail calls
// it when the action ends, if the action didn't.
func ReceiveUpload(c controller, limit *UploadLimit, o ReceiveOptions) (done func(), err error) {
	owner := c.base()
	r := owner.Request
	switch {
	case owner.out == nil:
		return nil, errors.New("web: ReceiveUpload needs a dispatched controller")
	case limit == nil || cap(limit.slots) == 0 || o.MaxBytes < 1 || o.Time < 0 || o.PerIP < 0:
		return nil, errors.New("web: ReceiveUpload needs an UploadLimit from NewUploadLimit and a positive MaxBytes")
	case r.MultipartForm != nil:
		return nil, errors.New("web: this form was already read. Call OpenFile")
	case r.ContentLength > o.MaxBytes:
		return nil, &http.MaxBytesError{Limit: o.MaxBytes}
	}
	leave, err := limit.enter(r, o.PerIP)
	if err != nil {
		return nil, err
	}
	done = sync.OnceFunc(func() {
		defer leave()
		if r.MultipartForm != nil {
			removeUploads(r, r.MultipartForm)
		}
	})
	owner.received = append(owner.received, done)
	if err = receive(owner.out.conn, r, o); err != nil {
		done()
		return nil, err
	}
	return done, nil
}

// releaseUploads runs after a panic too.
func (c *Controller) releaseUploads() {
	for _, done := range c.received {
		done()
	}
	c.received = nil
}

func (l *UploadLimit) enter(r *http.Request, perIP int) (leave func(), err error) {
	refusal := &ThrottleError{Scope: "uploads", Status: http.StatusServiceUnavailable, RetryAfter: time.Second}
	if perIP == 0 {
		free, busy := l.Try()
		if busy != nil {
			return nil, refusal
		}
		return free, nil
	}
	address := RemoteNetwork(r)
	if address == "" {
		return nil, errors.New("web: PerIP needs the client's address. Behind a proxy on a socket, name it with TrustProxies")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.from[address] >= perIP {
		return nil, refusal
	}
	free, busy := l.Try()
	if busy != nil {
		return nil, refusal
	}
	l.from[address]++
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.from[address]--; l.from[address] == 0 {
			delete(l.from, address)
		}
		free()
	}, nil
}

// waitFor gives a body up to limit to arrive, as long as its sender isn't silent. Call
// arrived once it was read. A limit of zero keeps the server's time.
func waitFor(w http.ResponseWriter, r *http.Request, limit time.Duration) (arrived func()) {
	if limit == 0 {
		return func() {}
	}
	body := &patientBody{ReadCloser: r.Body, conn: http.NewResponseController(w), end: time.Now().Add(limit)}
	allowed := writeTimeout(r.Context())
	body.answerWithin(limit, allowed)
	r.Body = body
	return func() { body.answerWithin(0, allowed) }
}

func receive(w http.ResponseWriter, r *http.Request, o ReceiveOptions) error {
	defer waitFor(w, r, o.Time)()
	r.Body = http.MaxBytesReader(w, r.Body, o.MaxBytes)
	err := parseMultipart(r, o.MaxBytes)
	if err == nil {
		return nil
	}
	if large, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return large
	}
	if stored := storageFailure(err); stored != nil {
		return stored
	}
	return errInvalidForm
}

// storageFailure returns nil unless the temporary folder is full or missing,
// which isn't the sender's doing.
func storageFailure(err error) error {
	if _, ok := errors.AsType[*fs.PathError](err); ok {
		return fmt.Errorf("web: store an upload: %w", err)
	}
	return nil
}

// patientBody moves the read deadline along while bytes arrive, up to end.
type patientBody struct {
	io.ReadCloser
	conn *http.ResponseController
	end  time.Time
	over bool
}

func (b *patientBody) Read(p []byte) (int, error) {
	if b.over {
		return 0, io.EOF
	}
	next := time.Now().Add(uploadIdle)
	if b.end.Before(next) {
		next = b.end
	}
	_ = b.conn.SetReadDeadline(next)
	n, err := b.ReadCloser.Read(p)
	if errors.Is(err, io.EOF) {
		// Go goes on reading, to notice when the client leaves, and a deadline would
		// cancel the work. Go drops its own deadline, but only at the first end.
		b.over = true
		_ = b.conn.SetReadDeadline(time.Time{})
	}
	return n, err
}

// answerWithin moves the write deadline to the server's own time from after now.
func (b *patientBody) answerWithin(after, allowed time.Duration) {
	var end time.Time
	if allowed > 0 {
		end = time.Now().Add(after + allowed)
	}
	// A recorder in a test has no deadlines to move.
	_ = b.conn.SetWriteDeadline(end)
}

func writeTimeout(ctx context.Context) time.Duration {
	if server, ok := ctx.Value(http.ServerContextKey).(*http.Server); ok {
		return server.WriteTimeout
	}
	return serverTimeout
}

// OpenFile opens the one file sent in a field, after FormProtection or ReceiveUpload has
// read the form. A large file is read from disk. Close it before the action ends. Return
// the error, or answer some yourself: ErrNoFile if the field is empty, 413 if the file
// has more than maxBytes and 400 for several files or text. Use SingleFile for the
// sender's name and type of the file.
func OpenFile(r *http.Request, name string, maxBytes int64) (multipart.File, error) {
	if maxBytes < 1 {
		return nil, errors.New("web: OpenFile needs a size limit")
	}
	if r.MultipartForm == nil {
		if media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err == nil && media == "multipart/form-data" {
			return nil, errors.New("web: OpenFile needs a form that was read. Call ReceiveUpload first")
		}
	}
	header, ok := SingleFile(r, name, math.MaxInt64)
	switch {
	case !ok:
		return nil, errUnexpectedFile
	case header == nil:
		return nil, ErrNoFile
	case header.Size > maxBytes:
		return nil, &http.MaxBytesError{Limit: maxBytes}
	}
	return header.Open()
}
