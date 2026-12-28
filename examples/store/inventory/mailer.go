package inventory

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/mail"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/record"
)

// RestockMailer sends outside the database transaction. The example
// defaults to local capture until a transport is wired.
type RestockMailer struct {
	Send         func(context.Context, []byte) error
	Origin, From string
}

// The provider answered both without taking the message, so it's safe to send again.
var (
	ErrMailUnavailable = errors.New("provider unavailable")
	ErrMailRejected    = errors.New("mail request rejected")
)

//go:embed restock_mailer
var templates embed.FS

var restockViews = sync.OnceValues(func() (*mailer.Views[RestockMailer, restockPage], error) {
	return restockTemplates(templates)
})

func restockTemplates(files fs.FS) (*mailer.Views[RestockMailer, restockPage], error) {
	return mailer.LoadViews[RestockMailer, restockPage](files, "restock_mailer/available")
}

type restockPage struct{ Product, Stop, Name string }

// Leave room for MIME expansion and the surrounding subject text.
// The full product name still belongs in the HTML body.
func subjectName(id int64, name string) string {
	if len(name) > 128 || strings.ContainsFunc(name, unicode.IsControl) {
		return fmt.Sprintf("Product #%d", id)
	}
	return name
}

func (m RestockMailer) sender() (mailer.Sender, error) {
	if m.From == "" && m.Origin == "" {
		return mailer.ParseSender("alerts@example.org")
	}
	return mailer.ParseSender(m.From)
}

// Local capture keeps the example's paths. Mail clients need absolute links.
func (m RestockMailer) message(e restock, base string) (mailer.Message, error) {
	views, err := restockViews()
	if err != nil {
		return mailer.Message{}, err
	}
	return m.render(views, e, base)
}

func (m RestockMailer) render(views *mailer.Views[RestockMailer, restockPage], e restock, base string) (mailer.Message, error) {
	s := e.Subscriber.Record
	page := restockPage{
		Name:    e.Name,
		Product: fmt.Sprintf("%s/products/%d", base, e.ProductID),
		Stop:    base + "/unsubscribe/" + url.PathEscape(s.Token),
	}
	sender, err := m.sender()
	if err != nil {
		return mailer.Message{}, err
	}
	msg := sender.Message(e.MessageID, s.Email, subjectName(e.ProductID, e.Name)+" is back in stock")
	msg.ReplyTo = mail.Address{Address: "stop+" + s.Token + "@" + sender.Domain()}
	msg.Headers = []mailer.Header{{
		Name: "List-Unsubscribe", Value: "<mailto:stop+" + url.QueryEscape(s.Token) + "@" + sender.Domain() + ">",
	}}
	return views.Render(m, page, msg)
}

func (m RestockMailer) compose(event restock) (mailer.Message, error) {
	origin, err := mailer.HTTPSOrigin(m.Origin)
	if err != nil {
		return mailer.Message{}, err
	}
	return m.message(event, origin)
}

// Preview uses synthetic subscription data and never calls the provider.
func (m RestockMailer) Preview() ([]byte, error) {
	letter, err := m.Sample(templates)
	if err != nil {
		return nil, err
	}
	return letter.Encode(time.Now())
}

// Sample renders the same synthetic restock for the browser and MIME previews.
func (m RestockMailer) Sample(files fs.FS) (mailer.Message, error) {
	origin, err := mailer.HTTPSOrigin(m.Origin)
	if err != nil {
		return mailer.Message{}, err
	}
	views, err := restockTemplates(files)
	if err != nil {
		return mailer.Message{}, err
	}
	e := restock{MessageID: "preview", ProductID: 1, Name: "Tea & coffee"}
	e.Subscriber.Record = &Subscriber{Email: "reader@example.org", Token: "preview"}
	return m.render(views, e, origin)
}

// A popular product can have thousands of subscribers. Stay below what the mail provider
// allows, whatever the number of workers.
var restockMail = job.Rate{Name: "restock-mail", Max: 50, Per: 10 * time.Second}

// RestockHandler captures mail locally unless a transport is configured.
// A cancellation after resolve cannot recall mail handed to the transport.
func (m RestockMailer) RestockHandler(db record.DB) job.Handler {
	if m.Send == nil {
		return captureRestock()
	}
	runner := job.Runner[restock]{Queue: restocks, Rules: []job.Rule[restock]{
		{Discard: true, Match: func(err error) bool { return errors.Is(err, job.ErrRecordNotFound) }},
		{Name: "provider", Report: true, Attempts: 2, Wait: job.Fixed(0, 0), Match: func(err error) bool { return errors.Is(err, ErrMailUnavailable) }},
	}}
	return runner.Handle(func(ctx context.Context, _ int64, event restock) error {
		if err := event.resolve(ctx, db); err != nil {
			return err
		}
		letter, err := m.compose(event)
		if err != nil {
			return err
		}
		wire, err := letter.Encode(time.Now())
		if err != nil {
			return err
		}
		if full := restockMail.Take(ctx, db); full != nil {
			return full // The job comes back when there's room.
		}
		return job.Once(ctx, db, "restock-mail:"+event.MessageID, func(ctx context.Context) error { return m.deliver(ctx, wire) })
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
	for _, refusal := range []error{ErrMailUnavailable, ErrMailRejected} {
		if errors.Is(err, refusal) {
			return job.NotApplied(refusal)
		}
	}
	for _, known := range []error{context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, known) {
			return known
		}
	}
	return errors.New("mail transport failed")
}
