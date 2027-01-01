package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/boot"
	"github.com/mbriggs/grail/examples/campfire/internal/settings"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/report"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		slog.Error("Campfire worker stopped", "error", err)
		os.Exit(1)
	}
}

func run(args []string) (result error) {
	check := len(args) == 1 && args[0] == "check"
	if len(args) != 0 && !check {
		return errors.New("usage: worker [check]")
	}
	concurrency, err := jobConcurrency(os.Getenv("JOB_CONCURRENCY"), runtime.GOMAXPROCS(0))
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	db, err := boot.Database(ctx)
	if err != nil && ctx.Err() != nil && !check {
		return nil // Asked to stop before it had started.
	}
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, db.Close()) }()
	return runQueues(ctx, db, concurrency, check)
}

func runQueues(ctx context.Context, db record.DB, concurrency int, check bool) (result error) {
	config, err := settings.Load()
	if err != nil {
		return err
	}
	streams := web.LoadMessageStreams()
	cleanup, cleanupErr := chat.RoomCleanup(db)
	moderation, moderationErr := chat.BannedContent(db, streams.Remove)
	media, mediaErr := chat.PrepareMedia(db, streams.Replace)
	hooks, hooksErr := chat.Webhooks(db, config.FileLimit, streams.Append)
	imports, importsErr := chat.ImportJobs(db, config.FileLimit)
	if err := errors.Join(cleanupErr, moderationErr, mediaErr, hooksErr, importsErr); err != nil {
		return err
	}
	worker := job.Worker{
		Concurrency: concurrency,
		Queues:      []job.Poll{cleanup, moderation, trimCable(db)},
	}
	if key := os.Getenv("VAPID_PUBLIC_KEY"); key != "" || os.Getenv("VAPID_PRIVATE_KEY") != "" {
		push, err := newProvider(key, os.Getenv("VAPID_PRIVATE_KEY"), os.Getenv("VAPID_CONTACT"))
		if err != nil {
			return err
		}
		defer push.sender.CloseIdleConnections()
		poll, err := push.poll(db)
		if err != nil {
			return err
		}
		worker.Queues = append(worker.Queues, poll)
	}
	if config.MailLinks.Enabled() {
		outbox, err := mailer.OpenDelivery(os.Getenv, "RESET_OUTBOX")
		if err != nil {
			return err
		}
		defer func() { result = errors.Join(result, outbox.Close()) }()
		delivery := accounts.AccountMailer{Origin: mailOrigin(), From: os.Getenv("MAILER_FROM_ADDRESS"), Deliver: outbox.Send}
		poll, err := delivery.Poll(db, config.MailLinks)
		if err != nil {
			return err
		}
		worker.Queues = append(worker.Queues, poll)
	}
	supervisor := job.Supervisor{}
	processes := []job.Process{
		worker.Process("default"),
		serial("transcoding", media),
		job.Worker{Queues: []job.Poll{hooks}, Concurrency: 4}.Process("webhooks"),
		serial("imports", imports),
	}
	if check {
		if err := supervisor.Check(processes...); err != nil {
			return err
		}
		fmt.Println("Campfire worker configuration is valid.")
		return nil
	}
	return supervisor.Run(job.WithLogging(report.WithEnvironment(ctx, os.Getenv), nil, "webhook_failure"), db, processes...)
}

func serial(name string, poll job.Poll) job.Process {
	return job.Worker{Queues: []job.Poll{poll}}.Process(name)
}

func jobConcurrency(raw string, cpus int) (int, error) {
	if raw == "" {
		return (cpus + 1) / 2, nil
	}
	n, err := strconv.ParseUint(raw, 10, 16)
	if err != nil || n == 0 {
		return 0, errors.New("JOB_CONCURRENCY must be between 1 and 65535")
	}
	return int(n), nil
}

func trimCable(db record.DB) job.Poll {
	stream := cable.Log{DB: db}
	return job.MaintenancePoll(func(ctx context.Context) (int64, bool, error) {
		const limit = 500
		n, err := stream.TrimOlderThan(ctx, 24*time.Hour, limit)
		visits, visitErr := chat.TrimVisits(ctx, db, limit)
		return n + visits, n == limit || visits == limit, errors.Join(err, visitErr)
	})
}

func mailOrigin() string {
	if origin := os.Getenv("BASE_URL"); strings.TrimSpace(origin) != "" {
		return origin
	}
	host, _, _ := strings.Cut(os.Getenv("TLS_DOMAIN"), ",")
	return "https://" + strings.TrimSpace(host)
}
