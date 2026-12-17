package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/mbriggs/grail/cable"
	domain "github.com/mbriggs/grail/examples/once/domain"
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
	limit, err := domain.AttachmentSize(os.Getenv("MAX_ATTACHMENT_SIZE"))
	if err != nil {
		return err
	}
	imports := job.Worker{Queues: []job.Poll{domain.ImportJobs(db, limit)}}
	bots := job.Worker{Queues: []job.Poll{domain.Webhooks(db, limit, web.RenderCreation())}}
	worker := job.Worker{Queues: []job.Poll{domain.RoomCleanup(db), domain.BannedContent(db, web.RenderRemoval()), trimCable(db)}}
	videos := job.Worker{Queues: []job.Poll{domain.PrepareVideos(db, web.RenderUpdate())}}
	if key := os.Getenv("VAPID_PUBLIC_KEY"); key != "" || os.Getenv("VAPID_PRIVATE_KEY") != "" {
		poll, err := pushMessages(db, key, os.Getenv("VAPID_PRIVATE_KEY"), os.Getenv("VAPID_CONTACT"))
		if err != nil {
			return err
		}
		worker.Queues = append(worker.Queues, poll)
	}
	if os.Getenv("RESET_KEY") != "" {
		dir := os.Getenv("RESET_OUTBOX")
		if dir == "" {
			return errors.New("set RESET_OUTBOX to a private directory for local mail")
		}
		outbox, err := os.OpenRoot(dir)
		if err != nil {
			return err
		}
		defer outbox.Close()
		polls, err := mailQueues(db, outbox)
		if err != nil {
			return err
		}
		worker.Queues = append(worker.Queues, polls...)
	}
	supervisor := job.Supervisor{}
	processes := []job.Process{worker.Process("default"), videos.Process("transcoding"), bots.Process("webhooks"), imports.Process("imports")}
	if check {
		if err := supervisor.CheckSQLite(processes...); err != nil {
			return err
		}
		fmt.Println("Campfire worker configuration is valid.")
		return nil
	}
	ctx = report.WithSubscriber(ctx, "log", report.Log(nil, "queue", "attempt", "job_id", "operation", "request_id"))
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

func mailQueues(db *sql.DB, outbox *os.Root) ([]job.Poll, error) {
	passwords, err := domain.NewPasswords(os.Getenv("RESET_KEY"))
	if err != nil {
		return nil, errors.New("set RESET_KEY to a hex-encoded 32-byte key")
	}
	// For production replace local capture with your delivery provider.
	delivery := domain.AccountMailer{Passwords: passwords, Origin: os.Getenv("RESET_ORIGIN"), From: os.Getenv("RESET_FROM"), Deliver: mailer.FileDelivery(outbox)}
	poll, err := delivery.ResetPoll(db)
	if err != nil {
		return nil, err
	}
	invites, err := domain.NewInvitationsByMail(os.Getenv("RESET_KEY"))
	if err != nil {
		return nil, err
	}
	verify, err := delivery.VerificationPoll(db, invites)
	if err != nil {
		return nil, err
	}
	return []job.Poll{poll, verify}, nil
}
