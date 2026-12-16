package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
	"golang.org/x/sync/semaphore"
)

// OriginalLink grants access to one attachment, independently of its preview.
type OriginalLink struct{ AccessToken string }

// Originals serves GET /originals/{token} from a private bucket. Use a
// dedicated signing purpose and a trusted transport that signs requests.
// DB supplies live attachment metadata. No local files are consulted.
type Originals struct {
	DB        *sql.DB
	Links     *signed.Verifier[OriginalLink]
	Transport http.RoundTripper
	Bucket    string
}

// Bound staging memory separately from the image decoder budget.
var downloads = semaphore.NewWeighted(4)

func (o Originals) attachment(r *http.Request) (inventory.ProductPhoto, error) {
	link, err := o.Links.Verify(r.PathValue("token"))
	if err != nil || link.AccessToken == "" {
		return inventory.ProductPhoto{}, sql.ErrNoRows
	}
	var photo inventory.ProductPhoto
	err = o.DB.QueryRowContext(r.Context(), `SELECT product_id,blob_key,filename FROM product_photos WHERE access_token=?1
 UNION ALL SELECT product_id,blob_key,filename FROM gallery_photos WHERE access_token=?1 AND preview IS NOT NULL`, link.AccessToken).Scan(&photo.ProductID, &photo.BlobKey, &photo.Filename)
	return photo, err
}

func (o Originals) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if err := o.download(w, r); err != nil {
		web.Failure(w, r, err)
	}
}

func (o Originals) download(w http.ResponseWriter, r *http.Request) error {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	photo, err := o.attachment(r)
	if err != nil {
		return err
	}
	if !photoDir.MatchString(photo.BlobKey) || o.Transport == nil {
		return errInvalidPhoto
	}
	if err := downloads.Acquire(ctx, 1); err != nil {
		return err
	}
	defer downloads.Release(1)
	url := o.objectURL(photo.BlobKey)
	head, err := o.metadata(ctx, url, false)
	if err != nil {
		return err
	}

	return web.Send(ctx, w, func(out http.ResponseWriter) error {
		// Stage exactly the headers ServeDownload would send. A HEAD
		// resolves conditions and ranges without reading the object.
		plan := &downloadPlan{ResponseWriter: out}
		probe := r.Clone(ctx)
		probe.Method = http.MethodHead
		storage.ServeDownload(plan, probe, photo.Filename, io.NewSectionReader(bytes.NewReader(nil), 0, head.ContentLength))
		if r.Method == http.MethodGet && (plan.status == 200 || plan.status == 206) {
			if err := o.fetch(ctx, plan, plan.Header(), plan.status, url, head.Header.Get("ETag")); err != nil {
				return err
			}
		}
		// The download may outlive the link or a product edit.
		current, err := o.attachment(r)
		if err != nil {
			return err
		}
		if current.BlobKey != photo.BlobKey || current.ProductID != photo.ProductID {
			return sql.ErrNoRows
		}
		return nil
	})
}

type objectMetadata struct {
	Header        http.Header
	ContentLength int64
}

func (o Originals) metadata(ctx context.Context, url string, checksum bool) (objectMetadata, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, url, nil)
	if err != nil {
		return objectMetadata{}, err
	}
	req.Header.Set("Accept-Encoding", "identity")
	if checksum {
		req.Header.Set("X-Amz-Checksum-Mode", "ENABLED")
	}
	head, err := o.Transport.RoundTrip(req)
	if err != nil {
		return objectMetadata{}, err
	}
	head.Body.Close()
	if head.StatusCode == 404 {
		return objectMetadata{}, sql.ErrNoRows
	}
	tag := head.Header.Get("ETag")
	if head.StatusCode != 200 || head.ContentLength < 1 || head.ContentLength > photoLimit ||
		len(tag) < 3 || tag[0] != '"' || tag[len(tag)-1] != '"' || strings.ContainsAny(tag[1:len(tag)-1], "\"\r\n") {
		return objectMetadata{}, errInvalidPhoto
	}
	return objectMetadata{Header: head.Header, ContentLength: head.ContentLength}, nil
}

type downloadPlan struct {
	http.ResponseWriter
	status int
}

func (w *downloadPlan) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (o Originals) fetch(ctx context.Context, dst io.Writer, header http.Header, status int, url, tag string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("If-Match", tag)
	span := header.Get("Content-Range")
	if status == 206 {
		bounds, _, _ := strings.Cut(strings.TrimPrefix(span, "bytes "), "/")
		req.Header.Set("Range", "bytes="+bounds)
	}
	size, err := strconv.ParseInt(header.Get("Content-Length"), 10, 64)
	if err != nil || size <= 0 || size > photoLimit {
		return errInvalidPhoto
	}
	res, err := o.Transport.RoundTrip(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == 404 || res.StatusCode == 412 {
		return sql.ErrNoRows
	}
	if res.StatusCode != status || res.Header.Get("ETag") != tag ||
		res.Header.Get("Content-Range") != span || res.ContentLength != size ||
		res.Header.Get("Content-Encoding") != "" {
		return errInvalidPhoto
	}
	_, err = io.CopyN(dst, res.Body, size)
	return err
}
