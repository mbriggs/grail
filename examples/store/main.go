package main

import (
	"cmp"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/examples/store/inventory"
	appweb "github.com/mbriggs/grail/examples/store/web"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailbox"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/web"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		slog.Error("Stockroom stopped", "error", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	if len(args) == 1 && args[0] == "preview" {
		data, err := (inventory.RestockMailer{Origin: "https://store.example.org", From: "alerts@example.org"}).Preview()
		if err != nil {
			return err
		}
		_, err = out.Write(data)
		return err
	}
	if len(args) == 0 {
		if err := web.CheckEnvironment(os.Getenv); err != nil {
			return err
		}
	} else if _, err := migrate.Environment(os.Getenv("GRAIL_ENV")); err != nil {
		return err
	}
	raw := os.Getenv("DATABASE_URL")
	if raw == "" {
		return errors.New("set DATABASE_URL to the store database and run db:prepare first")
	}
	cfg, err := pgxpool.ParseConfig(raw)
	if err != nil {
		return err
	}
	if os.Getenv("STORE_LOG_SQL") == "1" {
		cfg.ConnConfig.Tracer = queryLog{slog.Default()}
	}
	db, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := migrate.CheckEnvironment(context.Background(), pg.Wrap(db), os.Getenv("GRAIL_ENV")); err != nil {
		return err
	}
	return runStore(pg.Wrap(db), args, out)
}
func runStore(db record.DB, args []string, out io.Writer) error {
	if len(args) > 0 {
		ctx := context.Background()
		switch args[0] {
		case "work", "worker", "workers":
			return runWorker(ctx, db, args[0], nil)
		case "mailbox":
			return deliveries.WriteMailbox(ctx, db, out)
		default:
			return errors.New("usage: store [work|worker|workers|mailbox|preview]")
		}
	}
	handler, err := storeHandler(db)
	if err != nil {
		return err
	}
	server := http.Server{
		Addr:              cmp.Or(os.Getenv("STORE_ADDR"), os.Getenv("GRAIL_ADDR")),
		Handler:           observeRequests(handler, slog.Default()),
		ReadHeaderTimeout: 5 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return web.Serve(ctx, &server)
}

func storeHandler(db record.DB) (http.Handler, error) {
	api := http.NewServeMux()
	api.Handle("/inbound", mailbox.Relay{DB: db, Password: os.Getenv("STORE_RELAY_PASSWORD"), MaxBytes: 1 << 20})
	edge := web.App{Env: os.Getenv, Health: true, API: api, Ready: func(ctx context.Context) error { return record.Ping(ctx, db) }}
	return storeRoutes(db, edge, os.Getenv("STORE_SECRET_KEY_BASE"), os.Getenv("STORE_FALLBACK_SECRET_KEY_BASE"))
}

func storeRoutes(db record.DB, edge web.App, current, fallback string) (http.Handler, error) {
	if current == "" && fallback != "" {
		return nil, errors.New("STORE_FALLBACK_SECRET_KEY_BASE requires STORE_SECRET_KEY_BASE")
	}
	var keys [][]byte
	for _, secret := range []string{fallback, current} {
		if secret == "" {
			continue
		}
		key, err := signed.DeriveKey([]byte(secret), "store encrypted notices")
		if err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return appweb.RoutesWithKeys(db, edge, keys...)
}

func runWorker(ctx context.Context, db record.DB, command string, transport http.RoundTripper) error {
	ctx = job.WithLogging(report.WithEnvironment(ctx, os.Getenv), nil, "receipt_id")
	m, err := restockMailer(transport)
	if err != nil {
		return err
	}
	reply, err := m.ReplyPoll(db)
	if err != nil {
		return err
	}
	runtime := job.Runtime{
		Handlers:  []job.Handler{m.RestockHandler(db), inventory.RestockFailureHandler()},
		Callbacks: []job.CallbackProducer{inventory.RestockCallback()},
		Worker:    job.Worker{Queues: []job.Poll{reply}},
	}
	cleanup, err := replyMaintenance(db, os.Getenv("STORE_INBOUND_RETENTION_DAYS"), time.Now)
	if err != nil {
		return err
	}
	if cleanup != nil {
		runtime.Worker.Queues = append(runtime.Worker.Queues, cleanup)
	}
	switch command {
	case "workers":
		return runtime.RunProcesses(ctx, db)
	case "work":
		return runtime.Drain(ctx, db)
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runtime.Run(ctx, db)
}

func restockMailer(transport http.RoundTripper) (inventory.RestockMailer, error) {
	endpoint, token := os.Getenv("STORE_MAIL_URL"), os.Getenv("STORE_MAIL_TOKEN")
	m := inventory.RestockMailer{From: os.Getenv("STORE_MAIL_FROM"), Origin: os.Getenv("STORE_MAIL_ORIGIN")}
	if endpoint == "" && token == "" && m.From == "" && m.Origin == "" {
		return m, nil
	}
	return m.WithProvider(endpoint, token, transport)
}
