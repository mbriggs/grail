package inventory

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5/pgxpool"
	"grail/internal/outbound"
	"grail/job"
	"grail/mailer"
)

// RestockMailer sends outside the database transaction. The example
// defaults to DeliverRestock's local capture until a transport is wired.
type RestockMailer struct {
	Origin, From string
	Send         func(context.Context, []byte) error
}

var ErrMailUnavailable = errors.New("provider unavailable")

var restockHTML = template.Must(template.New("restock").Parse(
	`<p><a href="{{.Product}}">{{.Name}}</a> is back in stock.</p><p><a href="{{.Stop}}">Unsubscribe</a></p>`))

type restockPage struct{ Product, Stop, Name string }

// Leave room for MIME expansion and the surrounding subject text.
// The full product name still belongs in the HTML body.
func subjectName(id int64, name string) string {
	if len(name) > 128 || strings.ContainsFunc(name, unicode.IsControl) {
		return fmt.Sprintf("Product #%d", id)
	}
	return name
}

// Local capture keeps the example's paths. Mail clients need absolute links.
func (e restock) message(base string) (mailer.Message, restockPage) {
	s := e.Subscriber.Record
	page := restockPage{
		Name:    e.Name,
		Product: fmt.Sprintf("%s/products/%d", base, e.ProductID),
		Stop:    base + "/unsubscribe/" + url.PathEscape(s.Token),
	}
	return mailer.Message{
		Recipient: s.Email,
		Subject:   subjectName(e.ProductID, e.Name) + " is back in stock",
		Body:      "View product: " + page.Product + "\nUnsubscribe: " + page.Stop,
	}, page
}

func (m RestockMailer) compose(id int64, event restock) (outbound.Letter, error) {
	origin, err := url.Parse(m.Origin)
	if err != nil || origin.Scheme != "https" || origin.Hostname() == "" || origin.User != nil || origin.RequestURI() != "/" || origin.Fragment != "" {
		return outbound.Letter{}, errors.New("expected an HTTPS store origin")
	}
	msg, page := event.message("https://" + origin.Host)
	var html bytes.Buffer
	if err := restockHTML.Execute(&html, page); err != nil {
		return outbound.Letter{}, err
	}
	_, domain, _ := strings.Cut(m.From, "@")
	return outbound.Letter{Message: msg, From: m.From, ID: fmt.Sprintf("restock-%d@%s", id, domain), HTML: template.HTML(html.String())}, nil
}

// Preview uses synthetic subscription data and never calls the provider.
func (m RestockMailer) Preview() ([]byte, error) {
	letter, err := m.preview()
	if err != nil {
		return nil, err
	}
	return letter.Encode(time.Now())
}

func (m RestockMailer) preview() (outbound.Letter, error) {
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
		{Name: "provider", Attempts: 2, Wait: job.Fixed(0, 0), Match: func(err error) bool { return errors.Is(err, ErrMailUnavailable) }},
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
		return m.Send(ctx, wire)
	})
}
