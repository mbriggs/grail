package inventory

import (
	"context"
	"crypto/rand"
	"errors"
	"net/mail"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/examples/store/locale"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

type restock struct {
	MessageID  string
	ProductID  int64
	Subscriber job.Reference[Subscriber, int64] `json:"SubscriberID"`
	Name       string
}

const restocks job.Queue[restock] = "stockroom.restock"

func (e *restock) resolve(ctx context.Context, db pg.DB) error {
	return e.Subscriber.Resolve(func(id int64) (Subscriber, error) {
		sub, err := Subscribers.Where(Subscribers.ID.Eq(id), Subscribers.ProductID.Eq(e.ProductID)).ForShare().First(ctx, pg.Wrap(db))
		if err != nil {
			return Subscriber{}, err
		}
		return *sub, nil
	})
}

// DeliverRestock checks that the subscription still exists before capturing mail.
func DeliverRestock(ctx context.Context, db pg.DB) (bool, error) {
	runner := job.Runner[restock]{
		Queue: restocks,
		Resolve: func(ctx context.Context, tx pgx.Tx, event *restock) error {
			return event.resolve(ctx, tx)
		},
		Rules: []job.Rule[restock]{
			{Discard: true, Match: func(err error) bool { return errors.Is(err, job.ErrRecordNotFound) }},
			{Name: "contention", Report: true, Attempts: 3, Wait: job.Polynomial(.15), Match: func(err error) bool {
				var violation *pgconn.PgError
				return errors.As(err, &violation) && (violation.Code == "40001" || violation.Code == "40P01")
			}},
		},
	}
	poll, pollErr := runner.HandleTx(func(ctx context.Context, tx pgx.Tx, id int64, event restock) error {
		msg, err := (RestockMailer{}).message(event, "")
		if err != nil {
			return err
		}
		return deliveries.Capture(ctx, tx, id, msg)
	}).Poll(db)
	if pollErr != nil {
		return false, pollErr
	}
	return poll(ctx)
}

type restockFailure struct {
	Name      string
	ProductID int64
}

const failures job.Queue[job.BatchNotification[restockFailure]] = "stockroom.restock_failed"

// RestockCallbacks gives a full delivery outage priority over partial failures.
func RestockCallbacks(db pg.DB) (job.Poll, error) {
	producer := failures.WithEnqueueHook(func(ctx context.Context, _ pgx.Tx, e *job.Entry[job.BatchNotification[restockFailure]], next job.Next) error {
		if e.Value.Failed == e.Value.Total {
			e.Options.Priority = -5
		}
		return next(ctx)
	})
	return job.BatchCallbacks(db, job.ForCallbacks(producer))
}

// DeliverRestockFailure captures the original batch outcome even after manual retries.
func DeliverRestockFailure(ctx context.Context, db pg.DB) (bool, error) {
	poll, pollErr := failures.HandleTx(func(ctx context.Context, tx pgx.Tx, id int64, b job.BatchNotification[restockFailure]) error {
		return deliveries.Capture(ctx, tx, id, failureNotice(ctx, b))
	}).Poll(db)
	if pollErr != nil {
		return false, pollErr
	}
	return poll(ctx)
}

func failureNotice(ctx context.Context, b job.BatchNotification[restockFailure]) mailer.Message {
	name := subjectName(b.Arguments.ProductID, b.Arguments.Name)
	text := locale.For(job.CurrentEnvironment(ctx).Locale)
	return mailer.Message{
		To:      []mail.Address{{Address: "inventory@example.invalid"}},
		Subject: text.Subject(name),
		Body:    text.Delivery(b.Failed, b.Total, int64(b.ID), b.Arguments.ProductID, b.FinishedAt.In(job.Location(ctx))),
	}
}

func (p Product) enqueueRestocks(ctx context.Context, tx record.Tx) error {
	subscribers := Products.Subscribers.For(&p)
	anySubscribers, err := subscribers.Exists(ctx, tx)
	if err != nil || !anySubscribers {
		return err
	}
	cb, err := job.Callback(failures, restockFailure{ProductID: p.ID, Name: p.Name}, job.Options{})
	if err != nil {
		return err
	}
	cb.RequireProducer = true
	_, err = job.StartBatch(ctx, tx, job.BatchOptions{
		OnFailure:   cb,
		Description: "Restock notifications",
		Metadata:    map[string]int64{"product_id": p.ID},
	}, func(work record.Tx, id job.BatchID) error {
		return subscribers.FindInBatches(ctx, work, record.BatchOptions[Subscriber]{Size: 500}, func(page []Subscriber) error {
			events := make([]restock, len(page))
			for i, s := range page {
				events[i] = restock{MessageID: rand.Text(), ProductID: p.ID, Subscriber: job.Ref[Subscriber](s.ID), Name: p.Name}
			}
			return restocks.EnqueueAllWith(ctx, work, events, job.Options{Batch: id})
		})
	})
	return err
}
