package main

import (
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
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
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
	return runStore(db, args, out)
}
func runStore(db *pgxpool.Pool, args []string, out io.Writer) error {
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
		Addr:              os.Getenv("STORE_ADDR"),
		Handler:           observeRequests(handler, slog.Default()),
		ReadHeaderTimeout: 5 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return web.Serve(ctx, &server)
}

func storeHandler(db *pgxpool.Pool) (http.Handler, error) {
	routes, err := storeRoutes(pg.Open(db), os.Getenv("STORE_SECRET_KEY_BASE"), os.Getenv("STORE_FALLBACK_SECRET_KEY_BASE"))
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.Handle("/inbound", mailbox.Relay{DB: db, Password: os.Getenv("STORE_RELAY_PASSWORD"), MaxBytes: 1 << 20})
	mux.Handle("/", routes)
	return web.TrustProxies(mux, os.Getenv("GRAIL_TRUSTED_PROXIES"))
}

func storeRoutes(db record.DB, current, fallback string) (http.Handler, error) {
	if current == "" {
		if fallback != "" {
			return nil, errors.New("STORE_FALLBACK_SECRET_KEY_BASE requires STORE_SECRET_KEY_BASE")
		}
		return appweb.Routes(db), nil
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
	return appweb.RoutesWithKeys(db, keys...)
}

func runWorker(ctx context.Context, db *pgxpool.Pool, command string, transport http.RoundTripper) error {
	ctx = job.WithLogging(ctx, nil, "receipt_id")
	m, err := restockMailer(transport)
	if err != nil {
		return err
	}
	callbacks, err := inventory.RestockCallbacks(db)
	if err != nil {
		return err
	}
	delivery := []job.Poll{
		func(ctx context.Context) (bool, error) { return m.ProcessReply(ctx, db) },
		func(ctx context.Context) (bool, error) {
			if m.Send == nil {
				return inventory.DeliverRestock(ctx, db)
			}
			return m.DeliverOne(ctx, db)
		},
		callbacks,
		func(ctx context.Context) (bool, error) { return inventory.DeliverRestockFailure(ctx, db) },
	}
	maintenance := []job.Poll{job.BatchMaintenance(pg.Wrap(db)), job.ConcurrencyMaintenance(db)}
	cleanup, err := replyMaintenance(db, os.Getenv("STORE_INBOUND_RETENTION_DAYS"), time.Now)
	if err != nil {
		return err
	}
	if cleanup != nil {
		maintenance = append(maintenance, cleanup)
	}
	if command == "workers" {
		return (job.ExecSupervisor{}).Run(ctx, db,
			job.Worker{Queues: delivery}.Process("delivery"),
			job.Worker{Queues: maintenance}.Process("maintenance"))
	}
	worker := job.Worker{Queues: append(delivery, maintenance...)}
	if command == "work" {
		return worker.Drain(ctx)
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	return (job.Supervisor{}).Run(ctx, db, worker.Process("store"))
}

func restockMailer(transport http.RoundTripper) (inventory.RestockMailer, error) {
	endpoint, token := os.Getenv("STORE_MAIL_URL"), os.Getenv("STORE_MAIL_TOKEN")
	m := inventory.RestockMailer{From: os.Getenv("STORE_MAIL_FROM"), Origin: os.Getenv("STORE_MAIL_ORIGIN")}
	if endpoint == "" && token == "" && m.From == "" && m.Origin == "" {
		return m, nil
	}
	return m.WithProvider(endpoint, token, transport)
}
