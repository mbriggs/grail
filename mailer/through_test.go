package mailer

import (
	"context"
	"errors"
	"net/mail"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/job"
)

// A service that an application sends through, which must never see mail that it shouldn't send.
func TestOpenDeliveryThrough(t *testing.T) {
	t.Parallel()
	timeout, refused := errors.New("the answer took too long"), job.NotApplied(errors.New("no such sender"))
	for name, tt := range map[string]struct {
		env     map[string]string // A folder replaces "dir" in OUTBOX.
		answer  error
		openErr error
		refuse  string   // What opening says.
		got     []string // Who the service sent to.
		opened  int
		unclear bool
	}{
		"production":           {env: map[string]string{"GRAIL_ENV": "production"}, got: []string{"dana@example.org", "customer@example.net"}, opened: 1},
		"a list":               {env: map[string]string{"MAIL_ONLY_TO": "@example.org"}, got: []string{"dana@example.org"}, opened: 1},
		"staging with a list":  {env: map[string]string{"GRAIL_ENV": "production", "MAIL_ONLY_TO": "@example.org"}, got: []string{"dana@example.org"}, opened: 1},
		"nobody on the list":   {env: map[string]string{"MAIL_ONLY_TO": "@example.com"}, opened: 1},
		"development":          {env: map[string]string{}, refuse: "MAIL_ONLY_TO"},
		"staging":              {env: map[string]string{"GRAIL_ENV": "staging"}, refuse: "MAIL_ONLY_TO"},
		"a list of nobody":     {env: map[string]string{"GRAIL_ENV": "production", "MAIL_ONLY_TO": ","}, refuse: "empty"},
		"a broken list":        {env: map[string]string{"GRAIL_ENV": "production", "MAIL_ONLY_TO": "dana"}, refuse: "invalid"},
		"an outbox":            {env: map[string]string{"OUTBOX": "dir"}},
		"an outbox, live":      {env: map[string]string{"OUTBOX": "dir", "GRAIL_ENV": "production"}},
		"a missing outbox":     {env: map[string]string{"OUTBOX": "no-such-folder", "GRAIL_ENV": "production"}, refuse: "no-such-folder"},
		"two places":           {env: map[string]string{"OUTBOX": "dir", "SMTP_ADDRESS": "localhost", "GRAIL_ENV": "production"}, refuse: "either"},
		"no credentials":       {env: map[string]string{"GRAIL_ENV": "production"}, openErr: errors.New("no credentials"), refuse: "no credentials", opened: 1},
		"accepted, no answer":  {env: map[string]string{"GRAIL_ENV": "production"}, answer: timeout, got: []string{"dana@example.org", "customer@example.net"}, opened: 1, unclear: true},
		"refused by a service": {env: map[string]string{"GRAIL_ENV": "production"}, answer: refused, got: []string{"dana@example.org", "customer@example.net"}, opened: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if tt.env["OUTBOX"] == "dir" {
				tt.env["OUTBOX"] = dir
			}
			var got []string
			calls, opened := 0, 0
			d, err := OpenDeliveryThrough(func(key string) string { return tt.env[key] }, "OUTBOX", func() (func(context.Context, Message) error, error) {
				opened++
				return func(_ context.Context, m Message) error {
					calls++
					got, _ = m.Destinations()
					return tt.answer
				}, tt.openErr
			})
			if opened != tt.opened {
				t.Errorf("opened the service %d times", opened)
			}
			if tt.refuse != "" {
				if err == nil || !strings.Contains(err.Error(), tt.refuse) {
					t.Errorf("got %v, want %q", err, tt.refuse)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = d.Close() }()
			m := relayMessage()
			m.To, m.Bcc = []mail.Address{{Address: "dana@example.org"}}, []mail.Address{{Address: "customer@example.net"}}
			if err = d.Send(t.Context(), m); !errors.Is(err, tt.answer) || err != nil && job.IsNotApplied(err) == tt.unclear {
				t.Errorf("got %v, and a retry is safe: %v", err, job.IsNotApplied(err))
			}
			if !slices.Equal(got, tt.got) || calls != min(len(tt.got), 1) {
				t.Errorf("called %d times for %q, want %q", calls, got, tt.got)
			}
			files, err := os.ReadDir(dir)
			if err != nil || len(files) != 1 && tt.env["OUTBOX"] != "" {
				t.Errorf("%d files in the outbox, %v", len(files), err)
			}
		})
	}
	env := func(string) string { return "" }
	if _, err := OpenDeliveryThrough(env, "OUTBOX", nil); err == nil {
		t.Error("accepted no service")
	}
	env = func(key string) string { return map[string]string{"GRAIL_ENV": "production"}[key] }
	if _, err := OpenDeliveryThrough(env, "OUTBOX", func() (func(context.Context, Message) error, error) { return nil, nil }); err == nil {
		t.Error("accepted a service that can't send")
	}
}

func TestOpenDeliveryGuardsRelay(t *testing.T) {
	t.Parallel()
	for _, env := range []string{"", "development", "test", "staging", "production"} {
		d, err := OpenDelivery(func(key string) string {
			return map[string]string{"GRAIL_ENV": env, "SMTP_ADDRESS": "localhost"}[key]
		}, "OUTBOX")
		if (err == nil) != (env == "production") {
			t.Errorf("%q: %v", env, err)
		}
		if err == nil {
			_ = d.Close()
		}
	}
}
