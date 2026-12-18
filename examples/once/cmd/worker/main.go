package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/mail"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/once/accounts"
	"github.com/mbriggs/grail/examples/once/chat"
	"github.com/mbriggs/grail/examples/once/internal/boot"
	"github.com/mbriggs/grail/examples/once/web"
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
	bots := job.Worker{Queues: []job.Poll{chat.Webhooks(db, limit, web.RenderCreation())}}
	worker := job.Worker{Queues: []job.Poll{chat.RoomCleanup(db), chat.BannedContent(db, web.RenderRemoval()), trimCable(db)}}
	media := job.Worker{Queues: []job.Poll{chat.PrepareMedia(db, web.RenderUpdate())}}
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
		polls, err := mailQueues(db, key, outbox)
		if err != nil {
			return err
		}
		worker.Queues = append(worker.Queues, polls...)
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
		return n, n == limit, err
	})
}

func mailQueues(db *sql.DB, key string, outbox *mailer.Delivery) ([]job.Poll, error) {
	passwords, err := accounts.NewPasswords(key)
	if err != nil {
		return nil, errors.New("set RESET_KEY to a hex-encoded 32-byte key")
	}
	from, err := mail.ParseAddress(os.Getenv("RESET_FROM"))
	if err != nil {
		return nil, errors.New("set RESET_FROM to a single sender address")
	}
	origin := os.Getenv("RESET_ORIGIN")
	if origin == "" {
		host, _, _ := strings.Cut(os.Getenv("TLS_DOMAIN"), ",")
		origin = "https://" + strings.TrimSpace(host)
	}
	delivery := accounts.AccountMailer{Passwords: passwords, Origin: origin, From: *from, Deliver: outbox.Send}
	poll, err := delivery.ResetPoll(db)
	if err != nil {
		return nil, err
	}
	invites, err := accounts.NewInvitationsByMail(key)
	if err != nil {
		return nil, err
	}
	verify, err := delivery.VerificationPoll(db, invites)
	if err != nil {
		return nil, err
	}
	return []job.Poll{poll, verify}, nil
}
