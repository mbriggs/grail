package preview_test

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"net/mail"
	"strings"
	"testing"

	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/preview"
)

func TestPreviewHeaders(t *testing.T) {
	m := ticket(t)
	m.Headers = []mailer.Header{{Name: "List-Unsubscribe", Value: "<mailto:leave+42@desk.test>"}}
	m.InReplyTo = "parent@desk.test"
	h, err := preview.New(m)
	if err != nil {
		t.Fatal(err)
	}
	m.Headers[0].Value = "replacement"
	w := serve(t, h, "GET", "/?part=headers")
	data := w.Body.String()
	if w.Code != 200 || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" || w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal(w.Code, w.Header())
	}
	for _, secret := range []string{"replacement", "blind@", "\r\nBcc:", "<img ", "download.txt", "off-page", "<script>"} {
		if strings.Contains(data, secret) {
			t.Fatalf("header preview leaked %q", secret)
		}
	}
	parsed, err := mail.ReadMessage(strings.NewReader(data + "\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"From": "agent@desk.test", "To": "owner@desk.test", "In-Reply-To": "<parent@desk.test>", "Subject": "Private headers", "List-Unsubscribe": "<mailto:leave+42@desk.test>", "Message-ID": "<ticket-74@desk.test>", "MIME-Version": "1.0"} {
		if got := parsed.Header.Get(key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if !strings.HasPrefix(parsed.Header.Get("Content-Type"), "multipart/mixed;") || parsed.Header.Get("Date") == "" {
		t.Fatal(data)
	}
	if got := serve(t, h, "HEAD", "/?part=headers"); got.Code != 200 || got.Body.Len() != 0 {
		t.Fatal(got)
	}
	if got := serve(t, h, "POST", "/?part=headers"); got.Code != 405 {
		t.Fatal(got)
	}
	m.Headers[0].Value = "bad\nvalue"
	if h, err := preview.New(m); err == nil || h != nil {
		t.Fatal("invalid header preview")
	}
}

func TestPreviewReload(t *testing.T) {
	var logs bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	calls, other := 0, 0
	text := "first"
	examples := preview.Catalog{
		"ticket": func() (mailer.Message, error) {
			calls++
			if text == "" {
				return mailer.Message{}, errors.New("private template hint")
			}
			return mailer.Message{Body: text}, nil
		},
		"other": func() (mailer.Message, error) { other++; return ticket(t), nil },
	}
	h, err := examples.Handler()
	if err != nil {
		t.Fatal(err)
	}
	delete(examples, "ticket")
	const path = "/?message=ticket&part=text/plain"
	if w := serve(t, h, "POST", path); w.Code != 405 || calls != 0 || other != 0 {
		t.Fatal(w.Code, calls, other)
	}
	if w := serve(t, h, "GET", "/?message=unknown"); w.Code != 404 || calls != 0 || other != 0 {
		t.Fatal(w.Code, calls, other)
	}
	if w := serve(t, h, "GET", path); w.Code != 200 || w.Body.String() != text || calls != 1 || other != 0 {
		t.Fatal(w, calls, other)
	}
	text = ""
	if w := serve(t, h, "GET", path); w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "private") || !strings.Contains(logs.String(), "private template hint") || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal(w, logs.String())
	}
	if w := serve(t, h, "GET", "/"); w.Code != 200 || !strings.Contains(w.Body.String(), "server log") || !strings.Contains(w.Body.String(), "part=headers") || strings.Contains(w.Body.String(), "private template hint") {
		t.Fatal(w)
	}
	if w := serve(t, h, "GET", "/?message=other&part=headers"); w.Code != 200 || !strings.Contains(w.Body.String(), "From: agent@desk.test") {
		t.Fatal(w)
	}
	text = "repaired"
	if w := serve(t, h, "GET", path); w.Code != 200 || w.Body.String() != text {
		t.Fatal(w)
	}
	if w := serve(t, h, "GET", "/?message=ticket&part=headers"); w.Code != 404 {
		t.Fatal(w)
	}
	for _, catalog := range []preview.Catalog{{"bad": nil}, {"": examples["other"]}} {
		if h, err := catalog.Handler(); h != nil || err == nil {
			t.Fatal("invalid catalog accepted")
		}
	}
}
