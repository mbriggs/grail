package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/mbriggs/grail/internal/assert"
)

// Bucket holds immutable originals in a private S3-compatible bucket.
// Supply a trusted bucket URL, a signing transport, a positive per-object
// byte limit and a deadline on each operation. Prefix selects a directory
// such as "inventory/". KeyPrefix selects keys such as "photo-" + rand.Text().
// Reserve keys in the application's database before issuing a PUT.
type Bucket struct {
	Transport              http.RoundTripper
	URL, Prefix, KeyPrefix string
	Limit                  int64
}

var _ Store = Bucket{}

var (
	bucketPrefix = regexp.MustCompile(`^([A-Za-z0-9_-][A-Za-z0-9_.-]*/)*$`)
	bucketETag   = regexp.MustCompile(`^"[^"\r\n]+"$`)
)

// Owns checks a key relative to Prefix. It makes no network request.
func (b Bucket) Owns(key string) bool { return owns(b.KeyPrefix, key) }

func (b Bucket) base(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := b.Check(); err != nil {
		return "", err
	}
	return strings.TrimRight(b.URL, "/"), nil
}

// Check validates the endpoint, namespace and byte budget without network I/O.
func (b Bucket) Check() error {
	u, err := url.Parse(b.URL)
	if err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" || u.User != nil || strings.ContainsAny(b.URL, "?#") {
		return fs.ErrInvalid
	}
	if b.Transport == nil || b.Limit <= 0 || !bucketPrefix.MatchString(b.Prefix) || !diskPrefix.MatchString(b.KeyPrefix) {
		return fs.ErrInvalid
	}
	return nil
}

func (b Bucket) request(ctx context.Context, method, key string, body io.Reader) (*http.Request, error) {
	if !b.Owns(key) {
		return nil, fs.ErrInvalid
	}
	base, err := b.base(ctx)
	if err != nil {
		return nil, err
	}
	return http.NewRequestWithContext(ctx, method, base+"/"+b.Prefix+key, body)
}

type bucketHeaders struct {
	fields http.Header
	status int
	size   int64
}

// PUT, DELETE and HEAD never transfer ownership of a response body.
func (b Bucket) headersOnly(req *http.Request) (bucketHeaders, error) {
	res, err := b.Transport.RoundTrip(req)
	if err != nil {
		return bucketHeaders{}, err
	}
	if res == nil || res.Body == nil {
		return bucketHeaders{}, fs.ErrInvalid
	}
	return bucketHeaders{fields: res.Header, status: res.StatusCode, size: res.ContentLength}, res.Body.Close()
}

// Required ETags and checksums are nonempty and must occur exactly once.
func singleHeader(h http.Header, key string) string {
	if values := h.Values(key); len(values) == 1 {
		return values[0]
	}
	return ""
}

func checksum(digest [sha256.Size]byte) string {
	return base64.StdEncoding.EncodeToString(digest[:])
}

func setPutConditions(req *http.Request, digest [sha256.Size]byte) map[string]string {
	headers := map[string]string{"If-None-Match": "*", "X-Amz-Checksum-Sha256": checksum(digest)}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return headers
}

// UploadRequest prepares a create-only browser PUT. Query-sign the request
// with a short expiry. Pass the returned options unchanged to upload.Respond
// and use ReadUpload to check the stored bytes before attaching them.
func (b Bucket) UploadRequest(ctx context.Context, key string, upload DirectUpload) (*http.Request, UploadOptions, error) {
	req, err := b.request(ctx, http.MethodPut, key, nil)
	if err != nil {
		return nil, UploadOptions{}, err
	}
	if upload.Size < 1 || upload.Size > b.Limit || upload.Media == "" || !visibleASCII(upload.Media) {
		return nil, UploadOptions{}, ErrInvalidUpload
	}
	req.ContentLength = upload.Size
	req.Header.Set("Content-Type", upload.Media)
	headers := setPutConditions(req, upload.Digest)
	return req, UploadOptions{Headers: headers, Verify: true}, nil
}

// Put attempts to publish data once. A false result without an error means
// the key exists. Verify its checksum before treating a retry as successful.
func (b Bucket) Put(ctx context.Context, key string, data []byte) (bool, error) {
	req, err := b.request(ctx, http.MethodPut, key, bytes.NewReader(data))
	if err != nil {
		return false, err
	}
	if len(data) == 0 || int64(len(data)) > b.Limit {
		return false, ErrInvalidUpload
	}
	assert.Equal(req.ContentLength, int64(len(data)), "storage: bucket payload length changed")
	setPutConditions(req, sha256.Sum256(data))
	res, err := b.headersOnly(req)
	if err != nil {
		return false, err
	}
	switch res.status {
	case http.StatusOK, http.StatusNoContent:
		return true, nil
	case http.StatusPreconditionFailed:
		return false, nil
	default:
		return false, fmt.Errorf("storage: bucket PUT returned HTTP %d", res.status)
	}
}

// Copy publishes the immutable original from src under the same key.
// It buffers at most Limit bytes plus one to detect overflow. If the object
// already exists, Copy checks its size and checksum before returning success.
// Keep the source reservation live or reconcile removals after the copy.
func (b Bucket) Copy(ctx context.Context, src Store, key string) error {
	if _, err := b.base(ctx); err != nil {
		return err
	}
	if b.Limit == math.MaxInt64 || src == nil || !b.Owns(key) || !src.Owns(key) {
		return fs.ErrInvalid
	}
	f, err := src.Open(ctx, key)
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(f, b.Limit+1))
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	created, err := b.Put(ctx, key, data)
	if err != nil || created {
		return err
	}
	return b.Verify(ctx, key, int64(len(data)), sha256.Sum256(data))
}

// Remove deletes an unreferenced original. A late PUT may require another
// cleanup pass. Never grant a new reservation for a removed key.
func (b Bucket) Remove(ctx context.Context, key string) error {
	req, err := b.request(ctx, http.MethodDelete, key, nil)
	if err != nil {
		return err
	}
	res, err := b.headersOnly(req)
	if err != nil {
		return err
	}
	switch res.status {
	case http.StatusOK, http.StatusNoContent, http.StatusNotFound:
		return nil
	default:
		return fmt.Errorf("storage: bucket DELETE returned HTTP %d", res.status)
	}
}

// Stat checks the size and strong HTTP entity tag without reading the body.
func (b Bucket) Stat(ctx context.Context, key string) (ObjectInfo, error) {
	return b.head(ctx, key, nil)
}

// Verify checks the size and SHA-256 reported by the bucket. The ETag is
// only a condition for subsequent reads, never proof of the file digest.
func (b Bucket) Verify(ctx context.Context, key string, size int64, digest [sha256.Size]byte) error {
	_, err := b.head(ctx, key, &DirectUpload{Size: size, Digest: digest})
	return err
}

func (b Bucket) head(ctx context.Context, key string, upload *DirectUpload) (ObjectInfo, error) {
	req, err := b.request(ctx, http.MethodHead, key, nil)
	if err != nil {
		return ObjectInfo{}, err
	}
	req.Header.Set("Accept-Encoding", "identity")
	if upload != nil {
		req.Header.Set("X-Amz-Checksum-Mode", "ENABLED")
	}
	res, err := b.headersOnly(req)
	if err != nil {
		return ObjectInfo{}, err
	}
	if res.status == http.StatusNotFound {
		return ObjectInfo{}, fs.ErrNotExist
	}
	if res.status != http.StatusOK {
		return ObjectInfo{}, fmt.Errorf("storage: bucket HEAD returned HTTP %d", res.status)
	}
	tag := singleHeader(res.fields, "ETag")
	if !bucketETag.MatchString(tag) {
		return ObjectInfo{}, errors.New("storage: expected a strong bucket ETag")
	}
	if res.size < 1 || res.size > b.Limit || len(res.fields.Values("Content-Encoding")) != 0 {
		return ObjectInfo{}, ErrInvalidUpload
	}
	if upload != nil && (res.size != upload.Size || singleHeader(res.fields, "X-Amz-Checksum-Sha256") != checksum(upload.Digest)) {
		return ObjectInfo{}, fmt.Errorf("%w: stored size or checksum does not match", ErrInvalidUpload)
	}
	return ObjectInfo{Size: res.size, ETag: tag}, nil
}
