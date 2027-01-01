package main

import (
	appweb "example.org/shop/web"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/record"
)

func queues(db record.DB, _ *mailer.Delivery) (job.Runtime, error) {
	list, err := appweb.ListProducts(db)
	return job.Runtime{Handlers: []job.Handler{list}}, err
}
