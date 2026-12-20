package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
)

type originalReader struct{ *bytes.Reader }

func (originalReader) Close() error { return nil }

// Open buffers one original up to Limit, pinned to its current ETag.
// Use ServeDownload when only a byte range may be requested.
func (b Bucket) Open(ctx context.Context, key string) (io.ReadSeekCloser, error) {
	info, err := b.Stat(ctx, key)
	if err != nil {
		return nil, err
	}
	data, err := b.fetch(ctx, key, info, info.Size, "")
	if err != nil {
		return nil, err
	}
	return originalReader{bytes.NewReader(data)}, nil
}

// ReadUpload verifies the stored checksum, then downloads that version and
// independently checks its bytes. The caller still validates the media type.
func (b Bucket) ReadUpload(ctx context.Context, key string, upload DirectUpload) ([]byte, error) {
	info, err := b.head(ctx, key, &upload)
	if err != nil {
		return nil, err
	}
	data, err := b.fetch(ctx, key, info, info.Size, "")
	if err != nil {
		return nil, err
	}
	if sha256.Sum256(data) != upload.Digest {
		return nil, ErrInvalidUpload
	}
	return data, nil
}

func (b Bucket) fetch(ctx context.Context, key string, info ObjectInfo, size int64, span string) (data []byte, err error) {
	req, err := b.request(ctx, http.MethodGet, key, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("If-Match", info.ETag)
	status := http.StatusOK
	if span != "" {
		bounds, _, _ := strings.Cut(strings.TrimPrefix(span, "bytes "), "/")
		req.Header.Set("Range", "bytes="+bounds)
		status = http.StatusPartialContent
	}
	res, err := b.Transport.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, res.Body.Close()) }()
	if res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusPreconditionFailed {
		return nil, fs.ErrNotExist
	}
	if res.StatusCode != status || len(res.Header.Values("ETag")) != 1 || res.Header.Get("ETag") != info.ETag ||
		res.ContentLength != size || res.Header.Get("Content-Range") != span ||
		len(res.Header.Values("Content-Range")) > 1 || len(res.Header.Values("Content-Encoding")) != 0 {
		return nil, errors.New("storage: bucket GET disagrees with the selected object or range")
	}
	var buf bytes.Buffer
	if _, err = io.CopyN(&buf, res.Body, size); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ServeDownload stages an authorized GET or HEAD, fetching only a requested
// single range. No headers are written until the complete range has arrived.
// Recheck any revocable authorization before committing a buffered response.
func (b Bucket) ServeDownload(w http.ResponseWriter, r *http.Request, key, filename string) error {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return fs.ErrInvalid
	}
	info, err := b.Stat(r.Context(), key)
	if err != nil {
		return err
	}
	// Resolve preconditions and ranges with the same rules as a local file.
	probe := r.Clone(r.Context())
	probe.Method = http.MethodHead
	plan := &downloadPlan{header: w.Header().Clone(), status: http.StatusOK}
	plan.header.Del("Content-Range")
	ServeDownload(plan, probe, filename, io.NewSectionReader(bytes.NewReader(nil), 0, info.Size))
	data := plan.Bytes()
	if r.Method == http.MethodGet && (plan.status == http.StatusOK || plan.status == http.StatusPartialContent) {
		size, parseErr := strconv.ParseInt(plan.header.Get("Content-Length"), 10, 64)
		if parseErr != nil || size <= 0 || size > info.Size {
			return fmt.Errorf("storage: invalid download length %q", plan.header.Get("Content-Length"))
		}
		data, err = b.fetch(r.Context(), key, info, size, plan.header.Get("Content-Range"))
		if err != nil {
			return err
		}
	}
	clear(w.Header())
	for k, v := range plan.header {
		w.Header()[k] = v
	}
	w.WriteHeader(plan.status)
	if r.Method == http.MethodGet && len(data) > 0 {
		_, err = w.Write(data)
	}
	return err
}

type downloadPlan struct {
	header http.Header
	bytes.Buffer
	status int
}

func (p *downloadPlan) Header() http.Header    { return p.header }
func (p *downloadPlan) WriteHeader(status int) { p.status = status }
