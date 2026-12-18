package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/internal/campfirepg/web"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/signed"
	platform "github.com/mbriggs/grail/web"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		if len(os.Args) > 1 && (os.Args[1] == "work" || os.Args[1] == "worker") {
			log.Fatalf("worker failed: %T", err)
		}
		log.Fatal(err)
	}
}

func publicOrigin(raw string) (string, error) {
	if raw == "" {
		return web.Origin, nil
	}
	u, err := url.Parse(raw)
	if err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil && !strings.HasSuffix(u.Host, ":") && (raw == u.Scheme+"://"+u.Host || raw == u.Scheme+"://"+u.Host+"/") {
		if port := u.Port(); port != "" {
			if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
				return "", errors.New("invalid CAMPFIRE_ORIGIN port")
			}
		}
		return u.Scheme + "://" + u.Host, nil
	}
	return "", errors.New("CAMPFIRE_ORIGIN must be an HTTP or HTTPS origin without credentials, path, query or fragment")
}

func run(args []string) error {
	return runEnv(args, os.Getenv, os.Stdout)
}

func runEnv(args []string, getenv func(string) string, out io.Writer) error {
	origin, err := publicOrigin(getenv("CAMPFIRE_ORIGIN"))
	if err != nil {
		return err
	}
	raw := getenv("DATABASE_URL")
	if raw == "" {
		return errors.New("set DATABASE_URL and run db:prepare first")
	}
	db, err := pgxpool.New(context.Background(), raw)
	if err != nil {
		return err
	}
	defer db.Close()
	config := web.Config{Origin: origin, MailDisabled: getenv("CAMPFIRE_MAIL") == "off"}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if len(args) > 0 {
		ctx = report.WithSubscriber(ctx, "log", report.Log(nil, "queue", "attempt", "job_id", "operation", "request_id"))
		return command(job.WithObserver(ctx, job.LogEvents(nil)), db, config, args, out)
	}
	config.Streams, err = streamVerifier(getenv("CAMPFIRE_STREAM_KEY"), getenv("CAMPFIRE_FALLBACK_STREAM_KEY"))
	if err != nil {
		return fmt.Errorf("CAMPFIRE_STREAM_KEY: %w", err)
	}
	startup, stop := context.WithTimeout(ctx, 30*time.Second)
	_, err = chat.EnsureMessageCounts(startup, db, false)
	stop()
	if err != nil {
		return fmt.Errorf("check room message counts: %w", err)
	}
	config.Cable = new(cable.Hub)
	go config.Cable.Listen(ctx, db.Config().ConnConfig)
	routes := config.Routes(db)
	handler, err := platform.TrustProxies(routes, getenv("GRAIL_TRUSTED_PROXIES"))
	if err != nil {
		return err
	}
	server := http.Server{Addr: "127.0.0.1:3001", Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second}
	return platform.ServeWithShutdown(ctx, &server, routes.Shutdown)
}

func buildWorker(db *pgxpool.Pool, config web.Config, patterns []string) (job.Worker, error) {
	handlers := []job.Handler{chat.RoomCleanupHandler(), chat.UnreadHandler(), chat.VerificationCleanupHandler(), trimHandler()}
	if !config.MailDisabled {
		invitations := chat.Invitations{DB: db}
		handlers = append(handlers, invitations.DeliveryHandler(config.Origin), chat.PasswordResetHandler(config.Origin))
	}
	poll, err := job.Select(db, patterns, handlers...)
	if err != nil {
		return job.Worker{}, err
	}
	return job.Worker{Queues: []job.Poll{poll, job.ConcurrencyMaintenance(db)}}, nil
}

func streamVerifier(current, fallback string) (*signed.Verifier[string], error) {
	if current == "" {
		if fallback != "" {
			return nil, errors.New("CAMPFIRE_FALLBACK_STREAM_KEY requires a current signing key")
		}
		key := make([]byte, 32)
		rand.Read(key)
		return signed.New[string]("", key)
	}
	if fallback != "" {
		return signed.New[string]("", []byte(fallback), []byte(current))
	}
	return signed.New[string]("", []byte(current))
}

func runDispatcher(ctx context.Context, db *pgxpool.Pool) error {
	return (job.Supervisor{}).Run(ctx, db, job.Dispatcher{}.Process("campfire-dispatch"))
}

func command(ctx context.Context, db *pgxpool.Pool, config web.Config, args []string, out io.Writer) error {
	switch args[0] {
	case "work", "worker":
		worker, err := buildWorker(db, config, args[1:])
		if err != nil {
			return err
		}
		if args[0] == "work" {
			return worker.Drain(ctx)
		}
		return (job.Supervisor{}).Run(ctx, db, worker.Process("campfire"))
	case "dispatcher":
		return runDispatcher(ctx, db)
	case "scheduler":
		scheduler, err := maintenance()
		if err != nil {
			return err
		}

		return (job.Supervisor{}).Run(ctx, db, scheduler.Process("campfire-schedules"))
	case "rooms:recount":
		return recountRooms(ctx, db, args[1:], out)
	case "mailbox":
		return deliveries.WriteMailbox(ctx, db, out)
	default:
		return errors.New("usage: campfire [work|worker|scheduler|dispatcher|mailbox|rooms:recount [ROOM_ID]]")
	}
}

func recountRooms(ctx context.Context, db *pgxpool.Pool, args []string, out io.Writer) error {
	if len(args) > 0 {
		id, err := strconv.ParseInt(args[0], 10, 64)
		if len(args) != 1 || err != nil || id < 1 {
			return errors.New("usage: campfire rooms:recount [ROOM_ID]")
		}
		count, err := chat.RecountRoom(ctx, db, id)
		if err == nil {
			_, err = fmt.Fprintf(out, "Room %d message count = %d\n", id, count)
		}
		return err
	}
	fixed, err := chat.EnsureMessageCounts(ctx, db, true)
	if err == nil {
		_, err = fmt.Fprintf(out, "Rooms corrected = %d\n", fixed)
	}
	return err
}
