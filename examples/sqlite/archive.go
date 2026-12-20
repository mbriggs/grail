package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Archives stores immutable VACUUM INTO snapshots in a private bucket.
// Use a signing transport, a trusted bucket URL and a context deadline.
type Archives struct {
	Transport http.RoundTripper
	Bucket    string
}

const archivePart = 5 << 20
const archiveLimit = 10000 * archivePart

type snapshot struct {
	transport http.RoundTripper
	url       string
	digest    [32]byte
}

func (a Archives) snapshot(sum [32]byte) snapshot {
	return snapshot{a.Transport, fmt.Sprintf("%s/snapshots/%x.sqlite", strings.TrimRight(a.Bucket, "/"), sum), sum}
}

// Save returns the snapshot digest. Keep the source immutable through
// completion. Retry the same file after an uncertain result.
func (a Archives) Save(ctx context.Context, file *os.File) ([32]byte, error) {
	var sum [32]byte
	info, err := file.Stat()
	if err != nil {
		return sum, err
	}
	size := info.Size()
	if size < 1 || size > archiveLimit || a.Transport == nil {
		return sum, errors.New("invalid archive source or transport")
	}
	h := sha256.New()
	for offset := int64(0); offset < size; offset += archivePart {
		if err := ctx.Err(); err != nil {
			return sum, err
		}
		n := min(size-offset, int64(archivePart))
		if _, err := io.CopyN(h, io.NewSectionReader(file, offset, n), n); err != nil {
			return sum, err
		}
	}
	copy(sum[:], h.Sum(nil))
	s := a.snapshot(sum)
	src := io.NewSectionReader(file, 0, size)
	if size < archivePart {
		data, err := io.ReadAll(src)
		if err != nil {
			return sum, err
		}
		if sha256.Sum256(data) != sum {
			return sum, errors.New("archive changed")
		}
		return sum, s.single(ctx, data)
	}
	return sum, s.multipart(ctx, src)
}

func (s snapshot) send(ctx context.Context, method, query string, data []byte, headers http.Header) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, s.url+query, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header[k] = v
	}
	res, err := s.transport.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode == 200 || method == "DELETE" && (res.StatusCode == 204 || res.StatusCode == 404) {
		return res, nil
	}
	return nil, errors.Join(fmt.Errorf("snapshot %s: HTTP %d", method, res.StatusCode), res.Body.Close())
}

func (s snapshot) single(ctx context.Context, data []byte) error {
	res, err := s.send(ctx, "PUT", "", data, http.Header{
		"If-None-Match":         {"*"},
		"X-Amz-Checksum-Sha256": {base64.StdEncoding.EncodeToString(s.digest[:])},
	})
	if err != nil {
		return s.reconcile(ctx, err)
	}
	return res.Body.Close()
}

type archivePartTag struct {
	Number   int    `xml:"PartNumber"`
	Tag      string `xml:"ETag"`
	Checksum string `xml:"ChecksumSHA256"`
}

type manifest struct {
	XMLName xml.Name         `xml:"CompleteMultipartUpload"`
	Parts   []archivePartTag `xml:"Part"`
}

func closeArchive(body io.Closer, result *error) {
	if err := body.Close(); err != nil {
		*result = errors.Join(*result, err)
	}
}

func (s snapshot) start(ctx context.Context) (query string, err error) {
	res, err := s.send(ctx, "POST", "?uploads", nil, http.Header{"X-Amz-Checksum-Algorithm": {"SHA256"}})
	if err != nil {
		return "", err
	}
	defer closeArchive(res.Body, &err)
	var init struct {
		XMLName  xml.Name `xml:"InitiateMultipartUploadResult"`
		UploadID string   `xml:"UploadId"`
	}
	if err := xml.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&init); err != nil {
		return "", err
	}
	if init.UploadID == "" {
		return "", errors.New("missing snapshot upload ID")
	}
	return "?uploadId=" + url.QueryEscape(init.UploadID), nil
}

func (s snapshot) multipart(ctx context.Context, src *io.SectionReader) (err error) {
	query, err := s.start(ctx)
	// A successful initiation can supply an upload ID even if closing
	// its response fails. Every acquired ID needs completion or abort.
	completed := false
	defer func() {
		if query != "" && !completed {
			err = errors.Join(err, s.abort(ctx, query))
		}
	}()
	if err != nil {
		return err
	}
	var m manifest
	h := sha256.New()
	for left := src.Size(); left > 0; {
		n := min(left, int64(archivePart))
		data := make([]byte, n)
		if _, err := io.ReadFull(src, data); err != nil {
			return err
		}
		h.Write(data)
		part, err := s.part(ctx, query, len(m.Parts)+1, data)
		if err != nil {
			return err
		}
		m.Parts = append(m.Parts, part)
		left -= n
	}
	if !bytes.Equal(h.Sum(nil), s.digest[:]) {
		return errors.New("archive changed")
	}
	if err := s.complete(ctx, query, m); err != nil {
		return s.reconcile(ctx, err)
	}
	completed = true
	return nil
}

func (s snapshot) part(ctx context.Context, query string, number int, data []byte) (result archivePartTag, err error) {
	sum := sha256.Sum256(data)
	checksum := base64.StdEncoding.EncodeToString(sum[:])
	res, err := s.send(ctx, "PUT", query+"&partNumber="+strconv.Itoa(number), data, http.Header{"X-Amz-Checksum-Sha256": {checksum}})
	if err != nil {
		return archivePartTag{}, err
	}
	defer closeArchive(res.Body, &err)
	tag := res.Header.Get("ETag")
	if tag == "" {
		return archivePartTag{}, errors.New("missing snapshot part ETag")
	}
	return archivePartTag{number, tag, checksum}, nil
}

func (s snapshot) complete(ctx context.Context, query string, m manifest) (err error) {
	data, err := xml.Marshal(m)
	if err != nil {
		return err
	}
	res, err := s.send(ctx, "POST", query, data, http.Header{"If-None-Match": {"*"}, "Content-Type": {"application/xml"}})
	if err != nil {
		return err
	}
	defer closeArchive(res.Body, &err)
	// S3 can return HTTP 200 before it knows whether assembly succeeded.
	var result struct {
		XMLName xml.Name `xml:"CompleteMultipartUploadResult"`
		ETag    string
	}
	if err := xml.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&result); err != nil {
		return err
	}
	if result.ETag == "" {
		return errors.New("missing snapshot ETag")
	}
	return nil
}

func (s snapshot) abort(ctx context.Context, query string) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	res, err := s.send(cleanup, "DELETE", query, nil, nil)
	if err != nil {
		return fmt.Errorf("abort snapshot upload: %w", err)
	}
	return res.Body.Close()
}

// A lost reply or concurrent publisher can leave the exact object in place.
func (s snapshot) reconcile(ctx context.Context, cause error) error {
	if err := s.copy(ctx, io.Discard); err != nil {
		return errors.Join(cause, err)
	}
	return nil
}

func (s snapshot) copy(ctx context.Context, w io.Writer) (err error) {
	res, err := s.send(ctx, "GET", "", nil, http.Header{"Accept-Encoding": {"identity"}})
	if err != nil {
		return err
	}
	defer closeArchive(res.Body, &err)
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, h), io.LimitReader(res.Body, archiveLimit+1))
	if err != nil {
		return err
	}
	if n == 0 || n > archiveLimit || !bytes.Equal(h.Sum(nil), s.digest[:]) {
		return errors.New("invalid snapshot digest or size")
	}
	return nil
}

// Restore publishes a verified copy at a new path. Never replace a live database.
func (a Archives) Restore(ctx context.Context, sum [32]byte, path string) (err error) {
	if a.Transport == nil {
		return errors.New("missing archive transport")
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".snapshot-*")
	if err != nil {
		return err
	}
	defer func() {
		if removeErr := os.Remove(f.Name()); removeErr != nil {
			err = errors.Join(err, removeErr)
		}
	}()
	if err = errors.Join(a.snapshot(sum).copy(ctx, f), f.Close()); err != nil {
		return err
	}
	return os.Link(f.Name(), path)
}
