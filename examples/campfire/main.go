package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/mbriggs/grail/examples/campfire/internal/boot"
	"github.com/mbriggs/grail/examples/campfire/web"
	platform "github.com/mbriggs/grail/web"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	db, err := boot.Database(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	// Let room and search reads overlap posts on the WAL database.
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)
	handler, err := web.ServerHandler(db, os.Getenv("GRAIL_TRUSTED_PROXIES"))
	if err != nil {
		return err
	}
	addr := os.Getenv("GRAIL_ADDR")
	if addr == "" {
		addr = "127.0.0.1:3000"
	}
	return platform.ServeWithShutdown(ctx, &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second}, handler.Sockets.Shutdown)
}
