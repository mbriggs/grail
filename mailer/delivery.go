package mailer

import (
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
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
	send sender
}

type sender = func(context.Context, Message) error

// OpenDelivery reads configuration once, without contacting the relay.
// Set either the named local outbox variable or SMTP_ADDRESS.
// SMTP uses STARTTLS on port 587 by default. SMTP_TLS=true selects
// implicit TLS. Set SMTP_PORT to override the port and SMTP_DOMAIN for
// the client's EHLO name. SMTP_USERNAME and SMTP_PASSWORD enable PLAIN
// authentication after certificate verification.
//
// MAIL_ONLY_TO limits who gets mail, as in OnlyTo. A relay needs it unless GRAIL_ENV is
// production, since a copy of the production database has real addresses. Set it on a staging
// system that runs as production too, which this can't tell apart.
func OpenDelivery(getenv func(string) string, outbox string) (*Delivery, error) {
	return openDelivery(getenv, outbox, nil)
}

// OpenDeliveryThrough is OpenDelivery for an application that sends through a service of its
// own. If neither the outbox nor SMTP_ADDRESS is set, it calls open and sends with the
// function that open returns, under the same rules for MAIL_ONLY_TO.
//
// That function gets a message once. It must not try again by itself, so turn off retries in
// the service's client. Give an error job.NotApplied if the service certainly refused the
// whole message. Any other error means that somebody may have got it, and job.Once then
// doesn't send it again. MAIL_ONLY_TO can leave a message with Bcc or Cc but nobody in To.
func OpenDeliveryThrough(getenv func(string) string, outbox string, open func() (func(context.Context, Message) error, error)) (*Delivery, error) {
	if open == nil {
		return nil, errors.New("mailer: missing a function that opens the service")
	}
	return openDelivery(getenv, outbox, open)
}

func openDelivery(getenv func(string) string, outbox string, open func() (sender, error)) (*Delivery, error) {
	if getenv == nil || outbox == "" {
		return nil, errors.New("mailer: missing delivery configuration")
	}
	list := getenv("MAIL_ONLY_TO")
	if list != "" { // Find a mistake before anything opens.
		if _, err := recipientList(list); err != nil {
			return nil, fmt.Errorf("MAIL_ONLY_TO: %w", err)
		}
	}
	d, err := openDestination(getenv, outbox, list, open)
	if err != nil {
		return nil, err
	}
	if list != "" {
		if d.send, err = OnlyTo(list, d.send); err != nil {
			return nil, errors.Join(fmt.Errorf("MAIL_ONLY_TO: %w", err), d.Close())
		}
	}
	return d, nil
}

func openDestination(getenv func(string) string, outbox, list string, open func() (sender, error)) (*Delivery, error) {
	dir, host := getenv(outbox), strings.TrimSpace(getenv("SMTP_ADDRESS"))
	production := getenv("GRAIL_ENV") == "production"
	switch {
	case dir != "" && host != "":
		return nil, fmt.Errorf("mailer: choose either %s or SMTP_ADDRESS", outbox)
	case dir != "":
		root, err := os.OpenRoot(dir)
		if err != nil {
			return nil, err
		}
		if production {
			slog.Warn("mail goes to a folder and to nobody else", "setting", outbox)
		}
		return &Delivery{dir: root, send: settled(FileDelivery(root))}, nil
	case host == "" && open == nil:
		return nil, fmt.Errorf("mailer: set %s or SMTP_ADDRESS", outbox)
	case list == "" && !production:
		return nil, fmt.Errorf("mailer: set MAIL_ONLY_TO to the addresses that may get mail, GRAIL_ENV=production to send to everyone, or %s to a folder", outbox)
	}
	if list == "" {
		slog.Info("mail goes to everyone, set MAIL_ONLY_TO if this isn't the real system")
	}
	if host == "" {
		send, err := open()
		if err == nil && send == nil {
			err = errors.New("mailer: the service has no send function")
		}
		if err != nil {
			return nil, err
		}
		return &Delivery{send: send}, nil
	}
	cfg, err := relaySettings(getenv, host)
	if err != nil {
		return nil, err
	}
	return &Delivery{send: settled(cfg.submit)}, nil
}

func (d *Delivery) Close() error {
	if d != nil && d.dir != nil {
		return d.dir.Close()
	}
	return nil
}

// Send submits the message once. Call it in job.Once, so that a job which runs again
// doesn't send it twice. Like Message.SendSMTP it returns ErrDeliveryUnknown if
// acknowledgement of DATA is lost. Other errors of a relay or the outbox have a method
// NotApplied that returns true: nobody has the message, and another try can't duplicate it.
// Errors of a function from OpenDeliveryThrough come back as they are.
func (d *Delivery) Send(ctx context.Context, m Message) error {
	if d == nil || d.send == nil {
		return notSent{errors.New("mailer: no delivery is configured")}
	}
	return d.send(ctx, m)
}

// settled is for a transport that knows when nobody got the message.
func settled(send sender) sender {
	return func(ctx context.Context, m Message) error { return unlessUnknown(send(ctx, m)) }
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
