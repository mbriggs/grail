package chat

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/mbriggs/grail/job"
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
	defer func() {
		// A completed reply is authoritative. Report cleanup separately,
		// without including the webhook URL or replaying the POST.
		if closeErr := res.Body.Close(); closeErr != nil {
			report.Send(ctx, errors.New("closing webhook response"), report.Options{Source: "campfire.webhook"})
		}
	}()
	if wait, busy := webhookBusy(res); busy && wait < webhookPatience-time.Since(w.asked) {
		return Draft{}, job.WaitUntil(time.Now().Add(wait), webhookStatus(res.StatusCode))
	}
	if res.StatusCode != http.StatusOK {
		return Draft{}, nil
	}
	kind, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil {
		kind = ""
	}
	if kind == "text/plain" || kind == "text/html" {
		return webhookText(ctx, res.Body)
	}
	return webhookFile(ctx, res.Body, kind, limit)
}

// Nobody still waits in the room for a bot after an hour.
const webhookPatience = time.Hour

type webhookStatus int

func (s webhookStatus) Error() string { return fmt.Sprintf("the bot answered with status %d", int(s)) }

// webhookBusy reads when a bot that turned the message away wants it again.
func webhookBusy(res *http.Response) (time.Duration, bool) {
	if res.StatusCode != http.StatusTooManyRequests && res.StatusCode != http.StatusServiceUnavailable {
		return 0, false
	}
	after := res.Header.Get("Retry-After")
	if seconds, err := strconv.Atoi(after); err == nil {
		return time.Duration(min(seconds, int(webhookPatience/time.Second))) * time.Second, seconds >= 0
	}
	at, err := http.ParseTime(after)
	return max(0, time.Until(at)), err == nil
}

func webhookText(ctx context.Context, src io.Reader) (Draft, error) {
	body := &webhookBody{src: src}
	text, err := io.ReadAll(io.LimitReader(body, MaxMessageBody+1))
	if err != nil {
		return webhookFailure(ctx, err)
	}
	if len(text) > MaxMessageBody {
		if err := body.checkPresent(); err != nil {
			return webhookFailure(ctx, err)
		}
		if !body.present {
			return Draft{}, nil
		}
		return webhookFailure(ctx, errors.New("oversized webhook text"))
	}
	if !utf8.Valid(text) {
		return webhookFailure(ctx, errors.New("invalid webhook text"))
	}
	if len(bytes.TrimSpace(text)) == 0 {
		return Draft{}, nil
	}
	return Draft{Body: string(text)}, nil
}

func webhookFailure(ctx context.Context, err error) (Draft, error) {
	if ctx.Err() != nil {
		return Draft{}, ctx.Err()
	}
	// The original error can contain the endpoint URL or credentials.
	reason := webhookReason(err)
	msg := "Failed to respond"
	if reason == "timeout" {
		msg += " within 7 seconds"
	}
	report.Send(ctx, fmt.Errorf("bot webhook: %s (%s)", msg, reason), report.Options{
		Source: "campfire.webhook", Fields: report.Fields{"webhook_failure": reason},
	})
	return Draft{Body: msg}, nil
}

func webhookReason(err error) string {
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	switch {
	case errors.Is(err, context.DeadlineExceeded) || os.IsTimeout(err):
		return "timeout"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection_refused"
	case errors.As(err, &dns):
		return "dns"
	case errors.As(err, &cert):
		return "certificate"
	case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
		return "eof"
	default:
		return "other"
	}
}

// Once checks the binary response for ASCII whitespace. Inspect the bytes
// as they spool so leading spaces and non-ASCII bytes survive unchanged.
type webhookBody struct {
	src     io.Reader
	present bool
}

func (b *webhookBody) Read(p []byte) (int, error) {
	n, err := b.src.Read(p)
	if !b.present {
		b.present = len(bytes.TrimLeft(p[:n], " \t\n\v\f\r")) != 0
	}
	return n, err
}

func (b *webhookBody) checkPresent() error {
	// A long, blank acknowledgement is still silent. Stop at the first
	// non-space byte, EOF or the request deadline without spooling more.
	var buf [4096]byte
	for !b.present {
		_, err := b.Read(buf[:])
		if report.IsOnly(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (b *webhookBody) spool(kind string, maxBytes int64) (*storage.Upload, error) {
	if !strings.Contains(kind, "/") {
		// No media type. Once still reports an oversized reply.
		if maxBytes == math.MaxInt64 {
			return nil, nil //nolint:nilnil // An empty media type has no body to decode.
		}
		n, err := io.Copy(io.Discard, io.LimitReader(b, maxBytes+1))
		if err == nil && n > maxBytes {
			return nil, storage.ErrUploadTooLarge
		}
		return nil, err
	}
	// Use Once's registry on every host. Keep unfamiliar payloads as
	// binary downloads without copying any header text into the filename.
	ext := cmp.Or(webhookExtensions[kind], ".bin")
	return storage.SpoolUpload(b, "attachment"+ext, kind, maxBytes)
}

func webhookFile(ctx context.Context, src io.Reader, kind string, limit AttachmentLimit) (Draft, error) {
	body := &webhookBody{src: src}
	maxBytes := int64(limit)
	if limit == 0 {
		maxBytes = math.MaxInt64
	}
	file, err := body.spool(kind, maxBytes)
	if errors.Is(err, storage.ErrUploadTooLarge) {
		if checkPresentErr := body.checkPresent(); checkPresentErr != nil {
			return webhookFailure(ctx, checkPresentErr)
		}
		if !body.present {
			return Draft{}, nil
		}
		return Draft{Body: "Failed to respond with a file larger than " + limit.Label()}, nil
	}
	if err != nil {
		var local *os.PathError
		if errors.As(err, &local) {
			return Draft{}, err
		}
		return webhookFailure(ctx, err)
	}
	if file == nil {
		return Draft{}, nil
	}
	if !body.present {
		return Draft{}, file.Close()
	}
	return Draft{File: file, Limit: int64(limit)}, nil
}
