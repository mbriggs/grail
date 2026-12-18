package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/boot"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/report"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}

func run(args []string) error {
	check := len(args) == 1 && args[0] == "check"
	if len(args) != 0 && !check {
		return errors.New("usage: worker [check]")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	db, err := boot.Database(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	limit, err := chat.AttachmentSize(os.Getenv("MAX_ATTACHMENT_SIZE"))
	if err != nil {
		return err
	}
	imports := job.Worker{Queues: []job.Poll{chat.ImportJobs(db, limit)}}
	streams := web.LoadMessageStreams()
	bots := job.Worker{Queues: []job.Poll{chat.Webhooks(db, limit, streams.Append)}}
	worker := job.Worker{Queues: []job.Poll{chat.RoomCleanup(db), chat.BannedContent(db, streams.Remove), trimCable(db)}}
	media := job.Worker{Queues: []job.Poll{chat.PrepareMedia(db, streams.Replace)}}
	if key := os.Getenv("VAPID_PUBLIC_KEY"); key != "" || os.Getenv("VAPID_PRIVATE_KEY") != "" {
		push, err := newProvider(key, os.Getenv("VAPID_PRIVATE_KEY"), os.Getenv("VAPID_CONTACT"))
		if err != nil {
			return err
		}
		defer push.sender.CloseIdleConnections()
		worker.Queues = append(worker.Queues, push.poll(db))
	}
	if key := boot.MailKey(); key != "" {
		outbox, err := mailer.OpenDelivery(os.Getenv, "RESET_OUTBOX")
		if err != nil {
			return err
		}
		defer outbox.Close()
		poll, err := mailPoll(db, key, outbox)
		if err != nil {
			return err
		}
		worker.Queues = append(worker.Queues, poll)
	}
	supervisor := job.Supervisor{}
	processes := []job.Process{worker.Process("default"), media.Process("transcoding"), bots.Process("webhooks"), imports.Process("imports")}
	if check {
		if err := supervisor.CheckSQLite(processes...); err != nil {
			return err
		}
		fmt.Println("Campfire worker configuration is valid.")
		return nil
	}
	ctx = report.WithSubscriber(ctx, "log", report.Log(nil, "queue", "attempt", "job_id", "operation", "request_id", "webhook_failure"))
	return supervisor.RunSQLite(job.WithObserver(ctx, job.LogEvents(nil)), db, processes...)
}

func trimCable(db *sql.DB) job.Poll {
	stream := cable.SQLite{DB: db}
	return job.MaintenancePoll(func(ctx context.Context) (int64, bool, error) {
		const limit = 500
		n, err := stream.TrimOlderThan(ctx, 24*time.Hour, limit)
		visits, visitErr := chat.TrimVisits(ctx, db, limit)
		return n + visits, n == limit || visits == limit, errors.Join(err, visitErr)
	})
}

func mailPoll(db *sql.DB, key string, outbox *mailer.Delivery) (job.Poll, error) {
	links, err := accounts.NewMailLinks(key)
	if err != nil {
		return nil, errors.New("set RESET_KEY to a hex-encoded 32-byte key")
	}
	origin := os.Getenv("RESET_ORIGIN")
	if origin == "" {
		host, _, _ := strings.Cut(os.Getenv("TLS_DOMAIN"), ",")
		origin = "https://" + strings.TrimSpace(host)
	}
	delivery := accounts.AccountMailer{Origin: origin, From: os.Getenv("RESET_FROM"), Deliver: outbox.Send}
	return delivery.Poll(db, links)
}
