package inventory

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
)

// RestockMailer sends outside the database transaction. The example
// defaults to DeliverRestock's local capture until a transport is wired.
type RestockMailer struct {
	Origin, From string
	Send         func(context.Context, []byte) error
}

var ErrMailUnavailable = errors.New("provider unavailable")

//go:embed restock_mailer
var templates embed.FS

var restockViews = sync.OnceValues(func() (*mailer.Views[RestockMailer, restockPage], error) {
	return mailer.LoadViews[RestockMailer, restockPage](templates, "restock_mailer/available")
})

type restockPage struct{ Product, Stop, Name string }

// Leave room for MIME expansion and the surrounding subject text.
// The full product name still belongs in the HTML body.
func subjectName(id int64, name string) string {
	if len(name) > 128 || strings.ContainsFunc(name, unicode.IsControl) {
		return fmt.Sprintf("Product #%d", id)
	}
	return name
}

func (m RestockMailer) domain() string {
	if m.From == "" {
		return "example.org"
	}
	_, domain, _ := strings.Cut(m.From, "@")
	return domain
}

// Local capture keeps the example's paths. Mail clients need absolute links.
func (m RestockMailer) message(e restock, base string) (mailer.Message, error) {
	views, err := restockViews()
	if err != nil {
		return mailer.Message{}, err
	}
	s := e.Subscriber.Record
	page := restockPage{
		Name:    e.Name,
		Product: fmt.Sprintf("%s/products/%d", base, e.ProductID),
		Stop:    base + "/unsubscribe/" + url.PathEscape(s.Token),
	}
	return views.Render(m, page, mailer.Message{
		To:      []mail.Address{{Address: s.Email}},
		ReplyTo: mail.Address{Address: "stop+" + s.Token + "@" + m.domain()},
		Subject: subjectName(e.ProductID, e.Name) + " is back in stock",
	})
}

func (m RestockMailer) compose(id int64, event restock) (mailer.Message, error) {
	origin, err := url.Parse(m.Origin)
	if err != nil || origin.Scheme != "https" || origin.Hostname() == "" || origin.User != nil || origin.RequestURI() != "/" || origin.Fragment != "" {
		return mailer.Message{}, errors.New("expected an HTTPS store origin")
	}
	msg, err := m.message(event, "https://"+origin.Host)
	if err != nil {
		return mailer.Message{}, err
	}
	msg.From.Address = m.From
	msg.ID = fmt.Sprintf("restock-%d@%s", id, m.domain())
	return msg, nil
}

// Preview uses synthetic subscription data and never calls the provider.
func (m RestockMailer) Preview() ([]byte, error) {
	letter, err := m.preview()
	if err != nil {
		return nil, err
	}
	return letter.Encode(time.Now())
}

func (m RestockMailer) preview() (mailer.Message, error) {
	e := restock{ProductID: 1, Name: "Tea & coffee"}
	e.Subscriber.Record = &Subscriber{Email: "reader@example.org", Token: "preview"}
	return m.compose(0, e)
}

// DeliverOne rechecks the subscription on every attempt. A cancellation
// after resolve cannot recall a message already handed to the transport.
func (m RestockMailer) DeliverOne(ctx context.Context, db *pgxpool.Pool) (bool, error) {
	if m.Send == nil {
		return false, errors.New("missing mail transport")
	}
	runner := job.Runner[restock]{Queue: restocks, Rules: []job.Rule[restock]{
		{Discard: true, Match: func(err error) bool { return errors.Is(err, job.ErrRecordNotFound) }},
		{Name: "provider", Report: true, Attempts: 2, Wait: job.Fixed(0, 0), Match: func(err error) bool { return errors.Is(err, ErrMailUnavailable) }},
	}}
	return runner.PerformOne(ctx, db, func(ctx context.Context, id int64, event restock) error {
		if err := event.resolve(ctx, db); err != nil {
			return err
		}
		letter, err := m.compose(id, event)
		if err != nil {
			return err
		}
		wire, err := letter.Encode(time.Now())
		if err != nil {
			return err
		}
		return m.deliver(ctx, wire)
	})
}

// Providers may echo the complete MIME message in a diagnostic. Only
// carry known failure classes into job reports and durable retry history.
func (m RestockMailer) deliver(ctx context.Context, wire []byte) (failure error) {
	defer func() {
		if recover() != nil {
			failure = errors.New("mail transport panicked")
		}
	}()
	err := m.Send(ctx, wire)
	if err == nil {
		return nil
	}
	for _, known := range []error{ErrMailUnavailable, context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, known) {
			return known
		}
	}
	return errors.New("mail transport failed")
}
