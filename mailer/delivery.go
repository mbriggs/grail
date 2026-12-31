package mailer

import (
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"net/textproto"
	"os"
	"strconv"
	"strings"
	"time"
)

// Delivery submits one message per call. Close it after the worker stops.
type Delivery struct {
	dir  *os.Root
	send func(context.Context, Message) error
}

// OpenDelivery reads configuration once, without contacting the relay.
// Set either the named local outbox variable or SMTP_ADDRESS.
// SMTP uses STARTTLS on port 587 by default. SMTP_TLS=true selects
// implicit TLS. Set SMTP_PORT to override the port and SMTP_DOMAIN for
// the client's EHLO name. SMTP_USERNAME and SMTP_PASSWORD enable PLAIN
// authentication after certificate verification. MAIL_ONLY_TO limits who gets mail, as in OnlyTo.
func OpenDelivery(getenv func(string) string, outbox string) (*Delivery, error) {
	if getenv == nil || outbox == "" {
		return nil, errors.New("mailer: missing delivery configuration")
	}
	d, err := openDestination(getenv, outbox)
	if err != nil {
		return nil, err
	}
	if list := getenv("MAIL_ONLY_TO"); list != "" {
		if d.send, err = OnlyTo(list, d.send); err != nil {
			return nil, errors.Join(fmt.Errorf("MAIL_ONLY_TO: %w", err), d.Close())
		}
	}
	return d, nil
}

func openDestination(getenv func(string) string, outbox string) (*Delivery, error) {
	dir, host := getenv(outbox), strings.TrimSpace(getenv("SMTP_ADDRESS"))
	switch {
	case dir != "" && host != "":
		return nil, fmt.Errorf("mailer: choose either %s or SMTP_ADDRESS", outbox)
	case dir != "":
		root, err := os.OpenRoot(dir)
		if err != nil {
			return nil, err
		}
		return &Delivery{dir: root, send: FileDelivery(root)}, nil
	case host == "":
		return nil, fmt.Errorf("mailer: set %s or SMTP_ADDRESS", outbox)
	}
	cfg, err := relaySettings(getenv, host)
	if err != nil {
		return nil, err
	}
	return &Delivery{send: cfg.submit}, nil
}

func (d *Delivery) Close() error {
	if d.dir != nil {
		return d.dir.Close()
	}
	return nil
}

// Send submits the message once. Call it in job.Once, so that a job which runs again
// doesn't send it twice. Like Message.SendSMTP it returns ErrDeliveryUnknown if
// acknowledgement of DATA is lost. Its other errors have a method NotApplied that returns
// true: the relay has no message, and another try can't duplicate it.
func (d *Delivery) Send(ctx context.Context, m Message) error {
	if d == nil || d.send == nil {
		return notSent{errors.New("mailer: no delivery is configured")}
	}
	return unlessUnknown(d.send(ctx, m))
}

func unlessUnknown(err error) error {
	if err == nil || errors.Is(err, ErrDeliveryUnknown) {
		return err
	}
	return notSent{err}
}

type notSent struct{ error }

func (e notSent) Unwrap() error  { return e.error }
func (notSent) NotApplied() bool { return true }

type relay struct {
	roots              *x509.CertPool
	host, port, domain string
	user, password     string
	implicit           bool
}

func relaySettings(getenv func(string) string, host string) (relay, error) {
	r := relay{host: host, port: getenv("SMTP_PORT"), domain: getenv("SMTP_DOMAIN"),
		user: getenv("SMTP_USERNAME"), password: getenv("SMTP_PASSWORD")}
	if strings.ContainsAny(host, " /@?#\r\n\t") || strings.Contains(host, ":") && net.ParseIP(host) == nil {
		return relay{}, errors.New("mailer: invalid SMTP_ADDRESS")
	}
	if strings.ContainsAny(r.domain, " \r\n\t") {
		return relay{}, errors.New("mailer: invalid SMTP_DOMAIN")
	}
	switch getenv("SMTP_TLS") {
	case "true":
		r.implicit = true
	case "", "false":
	default:
		return relay{}, errors.New("mailer: invalid SMTP_TLS")
	}
	if r.port == "" {
		r.port = "587"
		if r.implicit {
			r.port = "465"
		}
	} else if n, err := strconv.ParseUint(r.port, 10, 16); err != nil || n == 0 {
		return relay{}, errors.New("mailer: invalid SMTP_PORT")
	}
	if (r.user == "") != (r.password == "") || strings.ContainsRune(r.user+r.password, 0) {
		return relay{}, errors.New("mailer: set SMTP_USERNAME and SMTP_PASSWORD together")
	}
	return r, nil
}

func (r relay) submit(ctx context.Context, msg Message) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(r.host, r.port))
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("mailer: SMTP connection failed: %w", err)
	}
	// Closing the socket may race with QUIT or cancellation. A close
	// error cannot undo the server's final DATA reply or justify a retry.
	closeConn := func() { _ = conn.Close() }
	defer closeConn()
	stop := context.AfterFunc(ctx, closeConn)
	defer stop()
	client, err := r.connect(conn)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	if err := msg.SendSMTP(client, time.Now()); err != nil {
		if ctx.Err() != nil && !errors.Is(err, ErrDeliveryUnknown) {
			return ctx.Err()
		}
		return err
	}
	// The positive DATA reply is final, even if QUIT fails.
	_ = client.Quit()
	return nil
}

func (r relay) connect(conn net.Conn) (*smtp.Client, error) {
	cfg := &tls.Config{ServerName: r.host, RootCAs: r.roots, MinVersion: tls.VersionTLS12}
	if r.implicit {
		conn = tls.Client(conn, cfg)
	}
	c, err := smtp.NewClient(conn, r.host)
	if err != nil {
		return nil, connectFailure("greeting", err)
	}
	if err := c.Hello(cmp.Or(r.domain, "localhost")); err != nil {
		return nil, connectFailure("hello", err)
	}
	if !r.implicit {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return nil, smtpWithoutSTARTTLS{}
		}
		if err := c.StartTLS(cfg); err != nil {
			return nil, connectFailure("STARTTLS", err)
		}
	}
	if r.user != "" {
		if err := c.Auth(smtp.PlainAuth("", r.user, r.password, r.host)); err != nil {
			return nil, connectFailure(authentication, err)
		}
	}
	return c, nil
}

// connectFailure keeps network and certificate errors, and only the code of a
// reply. The code isn't a *textproto.Error, which means the relay refused the
// message: a caller may drop that message, but a wrong password can be fixed.
func connectFailure(step string, err error) error {
	if reply, ok := errors.AsType[*textproto.Error](err); ok {
		if step == authentication {
			return smtpSignInRefused(reply.Code)
		}
		return smtpConnectionRefused{step, reply.Code}
	}
	if _, ok := errors.AsType[textproto.ProtocolError](err); ok { // It quotes the reply.
		return smtpReplyInvalid(step)
	}
	return fmt.Errorf("mailer: SMTP %s failed: %w", step, err)
}

const authentication = "authentication"

// A production log shows only the types of errors, so each cause has its own.
type (
	smtpSignInRefused     int
	smtpConnectionRefused struct {
		step string
		code int
	}
	smtpReplyInvalid    string
	smtpWithoutSTARTTLS struct{}
)

func (e smtpSignInRefused) Error() string {
	return fmt.Sprintf("mailer: SMTP %s failed with code %d", authentication, int(e))
}

func (e smtpConnectionRefused) Error() string {
	return fmt.Sprintf("mailer: SMTP %s failed with code %d", e.step, e.code)
}

func (e smtpReplyInvalid) Error() string { return "mailer: SMTP " + string(e) + " failed" }

func (smtpWithoutSTARTTLS) Error() string { return "mailer: the relay doesn't offer STARTTLS" }
