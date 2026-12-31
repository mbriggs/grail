package imports

import (
	"context"
	"errors"
	"io"
	"math"
	"mime"
	"net"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/mbriggs/grail/publichttp"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/storage"
	"golang.org/x/net/http2"
)

// ErrUnavailable reports a server that is down, busy or cut off. Trying again may help.
var ErrUnavailable = errors.New("attachment unavailable for now")

// Download returns nil for an attachment that can't be had, such as a deleted one. A
// failure of this machine, such as a full disk, is an error of its own. Never propagate a
// URL error to a job record: Slack private download links contain credentials.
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
		if report.IsOnly(err, ErrUnreadable) || report.IsOnly(err, storage.ErrUploadTooLarge) {
			return nil, ctx.Err()
		}
		return upload, err
	}
	upload, err := download(ctx, publichttp.Transport{Timeout: 30 * time.Second}, file, limit)
	if upload == nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return upload, err
}

// A damaged entry skips one attachment. A local spool failure stops the job.
type assetReader struct {
	ctx context.Context //nolint:containedctx // Cancel reads with the active download.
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

// errRemote stands for a failure to read from the server. It names no address.
var errRemote = errors.New("remote attachment cut off")

type remoteBody struct{ io.Reader }

func (r remoteBody) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err == nil || err == io.EOF {
		return n, err
	}
	if _, large := errors.AsType[*http.MaxBytesError](err); large {
		return n, storage.ErrUploadTooLarge
	}
	return n, errRemote
}

// spoolError keeps any failure of this machine, even beside one of the server.
func spoolError(err error) error {
	if report.IsOnly(err, errRemote) {
		return ErrUnavailable
	}
	return err
}

// A name that doesn't exist and an address we refuse to call stay that way.
func temporary(err error) bool {
	if timeout, ok := errors.AsType[net.Error](err); ok && timeout.Timeout() {
		return true
	}
	if dns, ok := errors.AsType[*net.DNSError](err); ok {
		return dns.IsTemporary
	}
	if _, reset := errors.AsType[http2.StreamError](err); reset {
		return true
	}
	_, broken := errors.AsType[*net.OpError](err)
	return broken || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

func download(ctx context.Context, tr http.RoundTripper, file File, limit int64) (*storage.Upload, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", file.URL, nil)
	if err != nil {
		return nil, nil //nolint:nilerr,nilnil // The export has no usable address, and the error shows it.
	}
	client := publichttp.Options{Transport: tr, Timeout: 5 * time.Minute, MaxBytes: limit}.Client()
	res, err := client.Do(req)
	if err != nil {
		if temporary(err) {
			return nil, ErrUnavailable
		}
		return nil, nil //nolint:nilerr,nilnil // As above.
	}
	defer func() {
		if closeErr := res.Body.Close(); closeErr != nil {
			report.Send(ctx, errors.New("closing remote attachment"), report.Options{Source: "campfire.import"})
		}
	}()
	switch code := res.StatusCode; {
	case code >= 500, code == http.StatusTooManyRequests, code == http.StatusRequestTimeout:
		return nil, ErrUnavailable
	case code != http.StatusOK:
		return nil, nil //nolint:nilnil // Download says what nil means.
	}
	kind, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	ext := strings.ToLower(path.Ext(file.Name))
	if kind == "text/html" && ext != ".htm" && ext != ".html" {
		return nil, nil //nolint:nilnil // As above.
	}
	upload, err := storage.SpoolUpload(remoteBody{res.Body}, file.Name, kind, limit)
	if report.IsOnly(err, storage.ErrUploadTooLarge) {
		return nil, nil //nolint:nilnil // As above.
	}
	return upload, spoolError(err)
}
