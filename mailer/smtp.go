package mailer

import (
	"errors"
	"net/smtp"
	"net/textproto"
	"slices"
	"time"
)

// ErrDeliveryUnknown means the server may have accepted the message.
// Retrying can deliver a duplicate.
var ErrDeliveryUnknown = errors.New("mailer: the server may have accepted the message")

// SendSMTP submits one message to a caller-configured SMTP client.
// Set connection deadlines, TLS and authentication before calling.
// Close the client on error. After success it can send another message
// or quit. A later Quit failure does not undo acceptance.
//
// SMTP refusals retain their *textproto.Error code but omit server text
// that may contain private addresses. No recipients receive DATA unless
// the server accepts every address.
//
// Every error but ErrDeliveryUnknown has a method NotApplied that returns true, so
// job.Once can send again.
func (m Message) SendSMTP(c *smtp.Client, at time.Time) error {
	return unlessUnknown(m.sendSMTP(c, at))
}

func (m Message) sendSMTP(c *smtp.Client, at time.Time) error {
	headers, to, err := m.recipients()
	if err != nil {
		return err
	}
	wire, err := m.encode(at, headers)
	if err != nil {
		return err
	}
	if c == nil {
		return errors.New("mailer: missing SMTP client")
	}
	if nonASCII(m.From.Address) || nonASCII(m.ReplyTo.Address) || slices.ContainsFunc(to, nonASCII) {
		if ok, _ := c.Extension("SMTPUTF8"); !ok {
			// Extension returns false both for a failed greeting and a missing extension.
			return errors.New("mailer: SMTP greeting failed or SMTPUTF8 unavailable")
		}
	}
	return m.sendEnvelope(c, to, wire)
}
func (m Message) sendEnvelope(c *smtp.Client, to []string, wire []byte) error {
	sender := m.From.Address
	if m.AutoReply {
		sender = ""
	}
	if err := c.Mail(sender); err != nil {
		return smtpFailure(err, false)
	}
	for _, recipient := range to {
		if err := c.Rcpt(recipient); err != nil {
			return smtpFailure(err, false)
		}
	}
	body, err := c.Data()
	if err != nil {
		return smtpFailure(err, false)
	}
	if _, err = body.Write(wire); err != nil {
		// Closing the DATA writer would submit a partial message.
		// The failed write decides delivery. Keep transport details private.
		if closeErr := c.Close(); closeErr != nil {
			return errors.Join(smtpFailure(err, false), errors.New("mailer: SMTP close failed"))
		}
		return smtpFailure(err, false)
	}
	if err = body.Close(); err != nil {
		return smtpFailure(err, true)
	}
	return nil
}

func smtpFailure(err error, submitted bool) error {
	if reply, ok := errors.AsType[*textproto.Error](err); ok && reply.Code >= 400 && reply.Code < 600 {
		return &textproto.Error{Code: reply.Code, Msg: "SMTP refusal"}
	}
	if submitted {
		return ErrDeliveryUnknown
	}
	return errors.New("mailer: SMTP exchange failed before submission")
}
