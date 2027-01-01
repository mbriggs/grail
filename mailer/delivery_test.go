package mailer

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http/httptest"
	"net/mail"
	"net/textproto"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/report"
)

func relayMessage() Message {
	return Message{ID: "reset@example.org", From: mail.Address{Address: "reset@example.org"},
		To: []mail.Address{{Address: "reader@example.org"}}, Subject: "Sign in", Body: "Hello"}
}

func TestOpenDelivery(t *testing.T) {
	dir := t.TempDir()
	env := map[string]string{"OUTBOX": dir}
	get := func(k string) string { return env[k] }
	d, err := OpenDelivery(get, "OUTBOX")
	if err != nil {
		t.Fatal(err)
	}
	if sendErr := d.Send(t.Context(), relayMessage()); sendErr != nil {
		t.Fatal(sendErr)
	}
	if closeErr := d.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if files, readDirErr := os.ReadDir(dir); readDirErr != nil || len(files) != 1 {
		t.Fatal(files, readDirErr)
	}
	for _, env := range []map[string]string{
		{}, {"OUTBOX": dir, "SMTP_ADDRESS": "localhost"}, {"SMTP_ADDRESS": "example.org:587"},
		{"SMTP_ADDRESS": "localhost", "SMTP_DOMAIN": "private\r\nMAIL FROM:"},
		{"SMTP_ADDRESS": "localhost", "SMTP_TLS": "yes"}, {"SMTP_ADDRESS": "localhost", "SMTP_PORT": "0"},
		{"SMTP_ADDRESS": "localhost", "SMTP_PORT": "65536"}, {"SMTP_ADDRESS": "localhost", "SMTP_USERNAME": "private"},
		{"SMTP_ADDRESS": "localhost", "SMTP_PASSWORD": "private"},
	} {
		env["GRAIL_ENV"] = "production"
		if _, openDeliveryErr := OpenDelivery(func(k string) string { return env[k] }, "OUTBOX"); openDeliveryErr == nil || strings.Contains(openDeliveryErr.Error(), "private") {
			t.Fatal("unsafe configuration", openDeliveryErr)
		}
	}
	delete(env, "OUTBOX")
	r, err := relaySettings(get, "localhost")
	if err != nil || r.port != "587" || r.user != "" || r.implicit {
		t.Fatal("bad relay defaults", err)
	}
}

func TestRelaySubmission(t *testing.T) {
	cert := httptest.NewTLSServer(nil)
	defer cert.Close()
	roots := x509.NewCertPool()
	roots.AddCert(cert.Certificate())
	for _, mode := range []string{"starttls", "implicit", "anonymous", "untrusted", "downgrade", "lost", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			defer testcases.Close(t, listener)
			if setDeadlineErr := listener.SetDeadline(time.Now().Add(10 * time.Second)); setDeadlineErr != nil {
				t.Fatal(setDeadlineErr)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			host, port, _ := net.SplitHostPort(listener.Addr().String())
			env := map[string]string{"GRAIL_ENV": "production", "SMTP_ADDRESS": host, "SMTP_PORT": port, "SMTP_DOMAIN": "app.example.org", "SMTP_USERNAME": "team", "SMTP_PASSWORD": "private"}
			if mode == "implicit" {
				env["SMTP_TLS"] = "true"
			}
			if mode == "anonymous" {
				delete(env, "SMTP_USERNAME")
				delete(env, "SMTP_PASSWORD")
			}
			if mode == "untrusted" || mode == "cancel" {
				d, openDeliveryErr := OpenDelivery(func(k string) string { return env[k] }, "OUTBOX")
				if openDeliveryErr != nil {
					t.Fatal(openDeliveryErr)
				}
				defer testcases.Close(t, d)
				runRelay(t, ctx, cancel, listener, cert.TLS, mode, d.Send)
				return
			}
			r, err := relaySettings(func(k string) string { return env[k] }, host)
			if err != nil {
				t.Fatal(err)
			}
			r.roots = roots
			runRelay(t, ctx, cancel, listener, cert.TLS, mode, r.submit)
		})
	}
}

func runRelay(t *testing.T, ctx context.Context, cancel context.CancelFunc, l net.Listener, cfg *tls.Config, mode string, send func(context.Context, Message) error) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- send(ctx, relayMessage()) }()
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	// Once STARTTLS succeeds, the TLS wrapper owns the underlying socket.
	closeRelay := sync.OnceFunc(func() { testcases.Close(t, conn) })
	defer closeRelay()
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	reader := textproto.NewReader(bufio.NewReader(conn))
	expect := func(reply, want string) {
		t.Helper()
		if _, err := fmt.Fprintf(conn, "%s\r\n", reply); err != nil {
			t.Fatal(err)
		}
		if got, err := reader.ReadLine(); err != nil || got != want {
			t.Fatalf("got %q, %v, want %q", got, err, want)
		}
	}
	const hello = "EHLO app.example.org"
	if mode != "implicit" {
		expect("220 ready", hello)
		if mode == "cancel" {
			// Accept can precede the return from DialContext. EHLO proves
			// cancellation must interrupt an established SMTP exchange.
			cancel()
			if line, err := reader.ReadLine(); line != "" || !errors.Is(err, io.EOF) {
				t.Fatalf("after cancellation got %q, %v, want EOF", line, err)
			}
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			return
		}
		expect("250-localhost\r\n250 STARTTLS", "STARTTLS")
		if mode == "downgrade" {
			if _, err := fmt.Fprint(conn, "454 private\r\n"); err != nil {
				t.Fatal(err)
			}
			if data, err := reader.ReadLine(); err == nil || data != "" {
				t.Fatal("continued in plaintext")
			}
			if err := <-done; err == nil || strings.Contains(err.Error(), "private") {
				t.Fatal(err)
			}
			return
		}
		if _, err := fmt.Fprint(conn, "220 ready\r\n"); err != nil {
			t.Fatal(err)
		}
	}
	secure := tls.Server(conn, cfg)
	if err := secure.HandshakeContext(ctx); mode == "untrusted" {
		if err == nil || <-done == nil {
			t.Fatal("untrusted certificate accepted")
		}
		return
	} else if err != nil {
		t.Fatal(err)
	}
	conn = secure
	reader = textproto.NewReader(bufio.NewReader(conn))
	if mode == "implicit" {
		expect("220 ready", hello)
	} else if got, err := reader.ReadLine(); got != hello || err != nil {
		t.Fatal(got, err)
	}
	reply := "250-localhost\r\n250 AUTH PLAIN"
	if mode != "anonymous" {
		expect(reply, "AUTH PLAIN "+base64.StdEncoding.EncodeToString([]byte("\x00team\x00private")))
		reply = "235 OK"
	}
	expect(reply, "MAIL FROM:<reset@example.org>")
	expect("250 OK", "RCPT TO:<reader@example.org>")
	expect("250 OK", "DATA")
	if _, err := fmt.Fprint(conn, "354 go\r\n"); err != nil {
		t.Fatal(err)
	}
	if data, err := reader.ReadDotBytes(); err != nil || !strings.Contains(string(data), "Hello") {
		t.Fatal("bad message", err)
	}
	if mode == "lost" {
		closeRelay()
		if err := <-done; !errors.Is(err, ErrDeliveryUnknown) {
			t.Fatal(err)
		}
		return
	}
	expect("250 accepted", "QUIT")
	closeRelay()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// Only a lost reply to the message itself leaves doubt. job.Once repeats the others.
func TestDeliveryNotApplied(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		err  error
		want bool
	}{{ErrDeliveryUnknown, false}, {errors.Join(errors.New("relay"), ErrDeliveryUnknown), false}, {context.DeadlineExceeded, true}, {errors.New("SMTP connection failed"), true}} {
		d := &Delivery{send: settled(func(context.Context, Message) error { return tt.err })}
		err := d.Send(t.Context(), Message{})
		none, ok := errors.AsType[interface {
			error
			NotApplied() bool
		}](err)
		if got := ok && none.NotApplied(); got != tt.want || !errors.Is(err, tt.err) {
			t.Errorf("%v: not applied is %v, want %v", tt.err, got, tt.want)
		}
	}
	if err := (&Delivery{send: func(context.Context, Message) error { return nil }}).Send(t.Context(), Message{}); err != nil {
		t.Error(err)
	}
}

// A worker's log has to tell a wrong name, certificate and password apart.
func TestRelayFailureCause(t *testing.T) {
	t.Parallel()
	cert := httptest.NewTLSServer(nil)
	defer cert.Close()
	roots := x509.NewCertPool()
	roots.AddCert(cert.Certificate())
	const hello = "250-localhost\r\n250 STARTTLS"
	for name, tt := range map[string]struct {
		implicit, trusted bool
		plain, secure     []string
		want, logged      string
	}{
		"greeting":           {plain: []string{"554 private"}, want: "mailer: SMTP greeting failed with code 554", logged: "mailer.smtpConnectionRefused"},
		"not SMTP":           {plain: []string{"private"}, want: "mailer: SMTP greeting failed", logged: "mailer.smtpReplyInvalid"},
		"hello":              {plain: []string{"220 ready", "550 private", "550 private"}, want: "mailer: SMTP hello failed with code 550", logged: "mailer.smtpConnectionRefused"},
		"no STARTTLS":        {plain: []string{"220 ready", "250 localhost"}, want: "mailer: the relay doesn't offer STARTTLS", logged: "mailer.smtpWithoutSTARTTLS"},
		"refused STARTTLS":   {plain: []string{"220 ready", hello, "454 private"}, want: "mailer: SMTP STARTTLS failed with code 454", logged: "mailer.smtpConnectionRefused"},
		"certificate":        {plain: []string{"220 ready", hello, "220 go"}, secure: []string{"250 localhost"}, want: "certificate", logged: "*tls.CertificateVerificationError"},
		"implicit":           {implicit: true, secure: []string{"220 ready"}, want: "certificate", logged: "*tls.CertificateVerificationError"},
		"password":           {trusted: true, plain: []string{"220 ready", hello, "220 go"}, secure: []string{"250-localhost\r\n250 AUTH PLAIN", "535 private"}, want: "mailer: SMTP authentication failed with code 535", logged: "mailer.smtpSignInRefused"},
		"password for later": {trusted: true, implicit: true, secure: []string{"220 ready", "250-localhost\r\n250 AUTH PLAIN", "454 private"}, want: "mailer: SMTP authentication failed with code 454", logged: "mailer.smtpSignInRefused"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			near, far := net.Pipe()
			defer testcases.Close(t, near)
			r := relay{host: "example.com", domain: "app.example.org", user: "team", password: "private", implicit: tt.implicit}
			if tt.trusted {
				r.roots = roots
			}
			go func() {
				defer func() { _ = far.Close() }()
				answerRelay(far, tt.plain, false)
				if tt.secure != nil {
					answerRelay(tls.Server(far, cert.TLS), tt.secure, tt.implicit)
				}
			}()
			_, err := r.connect(near)
			if err == nil || strings.Contains(err.Error(), "private") {
				t.Fatal("missing cause or leaked text:", err)
			}
			var log strings.Builder
			ctx := report.WithSubscriber(t.Context(), "log", report.Log(slog.New(slog.NewTextHandler(&log, nil))))
			report.Send(ctx, notSent{err}, report.Options{})
			if !strings.Contains(log.String(), tt.logged) {
				t.Errorf("a production log doesn't say %s: %s", tt.logged, &log)
			}
			if tt.want == "certificate" {
				if _, ok := errors.AsType[*tls.CertificateVerificationError](err); !ok {
					t.Fatal("lost the certificate error:", err)
				}
				return
			}
			if err.Error() != tt.want {
				t.Fatalf("got %q, want %q", err, tt.want)
			}
			// Callers give up on a message when this type has a 5xx code.
			if _, ok := errors.AsType[*textproto.Error](err); ok {
				t.Fatal("a failed connection looks like a refused message")
			}
		})
	}
}

// answerRelay sends each reply after the client's next line. The first plain or implicit reply is the greeting.
func answerRelay(conn net.Conn, replies []string, greets bool) {
	lines := bufio.NewReader(conn)
	for i, reply := range replies {
		_, secure := conn.(*tls.Conn)
		if i > 0 || secure && !greets {
			if _, err := lines.ReadString('\n'); err != nil {
				return
			}
		}
		if _, err := fmt.Fprintf(conn, "%s\r\n", reply); err != nil {
			return
		}
	}
}

func TestRelayConnectionCause(t *testing.T) {
	t.Parallel()
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	host, port, _ := net.SplitHostPort(listener.Addr().String())
	testcases.Close(t, listener)
	if err := (relay{host: host, port: port}).submit(t.Context(), relayMessage()); !errors.Is(err, syscall.ECONNREFUSED) {
		t.Fatal(err)
	}
}
