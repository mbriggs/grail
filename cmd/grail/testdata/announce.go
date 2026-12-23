package web

import (
	"context"

	"example.org/shop/web/streams"
	"github.com/mbriggs/grail/helper"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/web"
)

const (
	headlines job.Queue[string]             = "headlines"
	headline  web.View[helper.Base, string] = "news/_headline"
)

// NewsPoll belongs in cmd/worker/queues.go. It lives here because this package
// embeds the views. Finishing a job and sending its row share one transaction.
func NewsPoll(db record.DB) (job.Poll, error) {
	live, err := streams.New(db, nil)
	if err != nil {
		return nil, err
	}
	views := web.MustLoadApplicationViews(files, "", headline)
	return headlines.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, text string) error {
		return live.News.For("front").Append(ctx, tx, views.Snapshot(), "headlines", headline, text)
	}).Poll(db)
}
