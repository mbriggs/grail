package inventory

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/record"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

type restock struct {
	ProductID  int64
	Subscriber job.Reference[Subscriber, int64] `json:"SubscriberID"`
	Name       string
}

const restocks job.Queue[restock] = "stockroom.restock"

func (e *restock) resolve(ctx context.Context, db record.DB) error {
	return e.Subscriber.Load(ctx, db, func(ctx context.Context, db record.DB, id int64) (Subscriber, error) {
		return Subscribers.Where(Subscribers.ID.Eq(id), Subscribers.ProductID.Eq(e.ProductID)).ForShare().First(ctx, db)
	})
}

// DeliverRestock checks that the subscription still exists before capturing mail.
func DeliverRestock(ctx context.Context, db record.DB) (bool, error) {
	runner := job.Runner[restock]{
		Queue: restocks,
		Resolve: func(ctx context.Context, tx pgx.Tx, event *restock) error {
			return event.resolve(ctx, tx)
		},
		Rules: []job.Rule[restock]{
			{Discard: true, Match: func(err error) bool { return errors.Is(err, job.ErrRecordNotFound) }},
			{Name: "contention", Report: true, Attempts: 3, Wait: job.Polynomial(.15), Match: func(err error) bool {
				var pg *pgconn.PgError
				return errors.As(err, &pg) && (pg.Code == "40001" || pg.Code == "40P01")
			}},
		},
	}
	return runner.WorkOneTx(ctx, db, func(ctx context.Context, tx pgx.Tx, id int64, event restock) error {
		msg, err := (RestockMailer{}).message(event, "")
		if err != nil {
			return err
		}
		return mailer.Capture(ctx, tx, id, msg)
	})
}

type restockFailure struct {
	ProductID int64
	Name      string
}

const failures job.Queue[job.BatchNotification[restockFailure]] = "stockroom.restock_failed"

// RestockCallbacks gives a full delivery outage priority over partial failures.
func RestockCallbacks(db record.DB) job.Poll {
	producer := job.Producer[job.BatchNotification[restockFailure]]{
		Queue: failures,
		AroundEnqueue: func(ctx context.Context, _ pgx.Tx, e *job.Entry[job.BatchNotification[restockFailure]], next job.Next) error {
			if e.Value.Failed == e.Value.Total {
				e.Options.Priority = -5
			}
			return next(ctx)
		},
	}
	return job.BatchCallbacks(db, job.ForCallbacks(producer))
}

// DeliverRestockFailure captures the original batch outcome even after manual retries.
func DeliverRestockFailure(ctx context.Context, db record.DB) (bool, error) {
	return failures.WorkOneTx(ctx, db, func(ctx context.Context, tx pgx.Tx, id int64, b job.BatchNotification[restockFailure]) error {
		return mailer.Capture(ctx, tx, id, failureNotice(ctx, b))
	})
}

func failureNotice(ctx context.Context, b job.BatchNotification[restockFailure]) mailer.Message {
	name := subjectName(b.Arguments.ProductID, b.Arguments.Name)
	msg := mailer.Message{Recipient: "inventory@example.invalid"}
	if job.CurrentEnvironment(ctx).Locale == "fr-CA" {
		at := b.FinishedAt.In(job.Location(ctx)).Format("2006-01-02 à 15 h 04 MST")
		fr := message.NewPrinter(language.CanadianFrench)
		msg.Subject = "Échec des avis de retour en stock pour " + name
		msg.Body = fr.Sprintf("Lot %s terminé le %s. %d sur %d avis non livrés. /products/%s", fmt.Sprint(b.ID), at, b.Failed, b.Total, fmt.Sprint(b.Arguments.ProductID))
	} else {
		msg.Subject = "Restock delivery failures for " + name
		msg.Body = fmt.Sprintf("Batch %d failed to deliver %d of %d notifications for /products/%d", b.ID, b.Failed, b.Total, b.Arguments.ProductID)
	}
	return msg
}

func (p Product) enqueueRestocks(ctx context.Context, tx pgx.Tx) error {
	subscribers := Products.Subscribers.For(p)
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
	}, func(work pgx.Tx, id job.BatchID) error {
		return subscribers.FindInBatches(ctx, work, record.BatchOptions[Subscriber]{Size: 500}, func(page []Subscriber) error {
			events := make([]restock, len(page))
			for i, s := range page {
				events[i] = restock{ProductID: p.ID, Subscriber: job.Ref[Subscriber](s.ID), Name: p.Name}
			}
			return restocks.EnqueueAllWith(ctx, work, events, job.Options{Batch: id})
		})
	})
	return err
}
