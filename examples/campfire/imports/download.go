package imports

import (
	"context"
	"errors"
	"io"
	"math"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/mbriggs/grail/publichttp"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/storage"
)

// Download returns nil for unavailable attachments. Never propagate a URL
// error to a job record: Slack private download links contain credentials.
func (p Plan) Download(ctx context.Context, channel string, file File, limit int64) (*storage.Upload, error) {
	if limit == 0 {
		limit = math.MaxInt64
	}
	if p.Source == "discord" && !remote(file.URL) {
		limit = min(limit, maxFileSize)
		r, err := p.openAsset(channel, file.URL, limit)
		if err != nil {
			return nil, ctx.Err()
		}
		defer func() {
			if closeErr := r.Close(); closeErr != nil {
				report.Send(ctx, errors.New("closing bundled attachment"), report.Options{Source: "campfire.import"})
			}
		}()
		upload, err := storage.SpoolUpload(assetReader{ctx, r}, file.Name, "", limit)
		if errors.Is(err, ErrUnreadable) || errors.Is(err, storage.ErrUploadTooLarge) {
			return nil, ctx.Err()
		}
		return upload, err
	}
	upload := download(ctx, publichttp.Transport{Timeout: 30 * time.Second}, file, limit)
	if upload == nil {
		return nil, ctx.Err()
	}
	return upload, nil
}

// A damaged entry skips one attachment. A local spool failure stops the job.
type assetReader struct {
	ctx context.Context //nolint:containedctx // This object owns the lifetime of one operation.
	src io.Reader
}

func (r assetReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.src.Read(p)
	if err != nil && err != io.EOF {
		return n, ErrUnreadable
	}
	return n, err
}

func remote(raw string) bool {
	scheme, _, _ := strings.Cut(raw, ":")
	return strings.EqualFold(scheme, "http") || strings.EqualFold(scheme, "https")
}

func download(ctx context.Context, tr http.RoundTripper, file File, limit int64) *storage.Upload {
	req, err := http.NewRequestWithContext(ctx, "GET", file.URL, nil)
	if err != nil {
		return nil
	}
	client := publichttp.Options{Transport: tr, Timeout: 5 * time.Minute, MaxBytes: limit}.Client()
	res, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer func() {
		if closeErr := res.Body.Close(); closeErr != nil {
			report.Send(ctx, errors.New("closing remote attachment"), report.Options{Source: "campfire.import"})
		}
	}()
	if res.StatusCode != http.StatusOK {
		return nil
	}
	kind, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	ext := strings.ToLower(path.Ext(file.Name))
	if kind == "text/html" && ext != ".htm" && ext != ".html" {
		return nil
	}
	upload, err := storage.SpoolUpload(res.Body, file.Name, kind, limit)
	if err != nil {
		return nil
	}
	return upload
}
