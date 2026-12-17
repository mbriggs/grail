package domain

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/storage"
)

// Administrators can configure internal services. Never forward the payload
// (which includes the bot key) to a redirect target.
var webhookClient = &http.Client{
	Timeout:       7 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (w webhookRequest) post(ctx context.Context, limit AttachmentLimit) (Draft, error) {
	data, err := json.Marshal(w.payload)
	if err != nil {
		return Draft{}, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", w.endpoint, bytes.NewReader(data))
	if err != nil {
		return Draft{}, errors.New("invalid bot webhook URL")
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := webhookClient.Do(req)
	if err != nil {
		return webhookFailure(ctx, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Draft{}, nil
	}
	kind, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil {
		return Draft{}, nil
	}
	if kind == "text/plain" || kind == "text/html" {
		text, err := io.ReadAll(io.LimitReader(res.Body, (64<<10)+1))
		if err != nil {
			return webhookFailure(ctx, err)
		}
		if len(text) > 64<<10 || !utf8.Valid(text) {
			return webhookFailure(ctx, errors.New("invalid webhook text"))
		}
		if len(bytes.TrimSpace(text)) == 0 {
			return Draft{}, nil
		}
		return Draft{Body: string(text)}, nil
	}
	return webhookFile(ctx, res.Body, kind, limit)
}

func webhookFailure(ctx context.Context, err error) (Draft, error) {
	if ctx.Err() != nil {
		return Draft{}, ctx.Err()
	}
	// A url.Error can expose endpoint credentials in the job log.
	msg := "Failed to respond"
	if errors.Is(err, context.DeadlineExceeded) || os.IsTimeout(err) {
		msg += " within 7 seconds"
	}
	var endpoint *url.Error
	if errors.As(err, &endpoint) {
		err = endpoint.Err
	}
	report.Send(ctx, fmt.Errorf("bot webhook: %s (%T)", msg, err), report.Options{Source: "campfire.webhook"})
	return Draft{Body: msg}, nil
}

func webhookFile(ctx context.Context, src io.Reader, kind string, limit AttachmentLimit) (Draft, error) {
	exts, err := mime.ExtensionsByType(kind)
	if err != nil || len(exts) == 0 {
		return Draft{}, nil
	}
	ext := exts[0]
	if kind == "image/jpeg" {
		ext = ".jpg"
	}
	maxBytes := int64(limit)
	if limit == 0 {
		maxBytes = math.MaxInt64
	}
	file, err := storage.SpoolUpload(src, "attachment"+ext, kind, maxBytes)
	if errors.Is(err, storage.ErrUploadTooLarge) {
		return Draft{Body: "Failed to respond with a file larger than " + strings.Replace(limit.Label(), "iB", "B", 1)}, nil
	}
	if err != nil {
		var local *os.PathError
		if errors.As(err, &local) {
			return Draft{}, err
		}
		return webhookFailure(ctx, err)
	}
	if file.Size == 0 {
		file.Close()
		return Draft{}, nil
	}
	return Draft{File: file, Limit: int64(limit)}, nil
}
