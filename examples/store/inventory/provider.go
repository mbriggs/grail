package inventory

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// WithProvider validates a preview before the worker can claim mail.
// A nil transport uses the system trust roots.
func (m RestockMailer) WithProvider(endpoint, token string, transport http.RoundTripper) (RestockMailer, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return RestockMailer{}, errors.New("STORE_MAIL_URL requires an HTTPS endpoint without credentials or fragment")
	}
	if token == "" || strings.IndexFunc(token, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
		return RestockMailer{}, errors.New("STORE_MAIL_TOKEN requires a nonempty printable ASCII token without spaces")
	}
	if _, err := m.Preview(); err != nil {
		return RestockMailer{}, errors.New("cannot render preview with STORE_MAIL_FROM and STORE_MAIL_ORIGIN")
	}
	client := http.Client{
		Transport:     transport,
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	m.Send = func(ctx context.Context, wire []byte) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(wire))
		if err != nil {
			return errors.New("invalid mail request")
		}
		req.Header.Set("Content-Type", "message/rfc822")
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return errors.New("mail request failed")
		}
		// A final 202 already accepted the message. A failure closing the
		// unused response body cannot change the status or justify a resend.
		_ = res.Body.Close()
		switch {
		case res.StatusCode == http.StatusAccepted:
			return nil
		// This provider documents that it answers these before it takes the message. Check
		// that for yours: a proxy in front can send some of them after the fact.
		case res.StatusCode == http.StatusServiceUnavailable:
			return ErrMailUnavailable
		case slices.Contains([]int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusUnprocessableEntity}, res.StatusCode):
			return ErrMailRejected
		default: // The message may have been taken first.
			return errors.New("mail request failed")
		}
	}
	return m, nil
}
