package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	domain "github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/examples/once/internal/boot"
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
		return errors.New("usage: passwords [check]")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	db, err := boot.Database(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	passwords, err := domain.NewPasswords(os.Getenv("RESET_KEY"))
	if err != nil {
		return errors.New("set RESET_KEY to a hex-encoded 32-byte key")
	}
	dir := os.Getenv("RESET_OUTBOX")
	if dir == "" {
		return errors.New("set RESET_OUTBOX to a private directory for local mail")
	}
	outbox, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer outbox.Close()
	// For production replace local capture with your delivery provider.
	delivery := domain.PasswordMailer{Passwords: passwords, Origin: os.Getenv("RESET_ORIGIN"), From: os.Getenv("RESET_FROM"), Deliver: mailer.FileDelivery(outbox)}
	poll, err := delivery.Poll(db)
	if err != nil {
		return err
	}
	invites, err := domain.NewInvitationsByMail(os.Getenv("RESET_KEY"))
	if err != nil {
		return err
	}
	verify, err := delivery.VerificationPoll(db, invites)
	if err != nil {
		return err
	}
	worker := job.Worker{Queues: []job.Poll{poll, verify}}
	if check {
		if err := worker.Check(); err != nil {
			return err
		}
		fmt.Println("Password worker configuration is valid.")
		return nil
	}
	ctx = report.WithSubscriber(ctx, "log", report.Log(nil, "queue", "attempt", "job_id", "operation", "request_id"))
	return worker.Run(job.WithObserver(ctx, job.LogEvents(nil)))
}
