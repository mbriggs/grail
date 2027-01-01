package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/mbriggs/grail/examples/campfire/internal/boot"
	appweb "github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/web"
)

func main() {
	if err := run(); err != nil {
		slog.Error("Campfire server stopped", "error", err)
		os.Exit(1)
	}
}

func run() (result error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := web.CheckEnvironment(os.Getenv); err != nil {
		return err
	}
	server, err := serverConfig()
	if err != nil {
		return err
	}
	db, err := boot.Database(ctx)
	if err != nil && ctx.Err() != nil {
		return nil // Asked to stop before it had started.
	}
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, db.Close()) }()
	// Let room and search reads overlap posts on the WAL database.
	db.SQLitePool().SetMaxOpenConns(4)
	db.SQLitePool().SetMaxIdleConns(4)
	handler, err := appweb.Routes(db)
	if err != nil {
		return err
	}
	server.Handler = handler
	return web.Serve(ctx, server, handler.Sockets.Shutdown)
}

// Match the transfer budgets in Campfire's container when serving directly.
func serverConfig() (*http.Server, error) {
	server := &http.Server{
		Addr:         os.Getenv("GRAIL_ADDR"),
		ReadTimeout:  5 * time.Minute,
		WriteTimeout: 5 * time.Minute,
		IdleTimeout:  time.Minute,
	}
	for _, setting := range []struct {
		timeout *time.Duration
		name    string
	}{
		{name: "HTTP_READ_TIMEOUT", timeout: &server.ReadTimeout},
		{name: "HTTP_WRITE_TIMEOUT", timeout: &server.WriteTimeout},
		{name: "HTTP_IDLE_TIMEOUT", timeout: &server.IdleTimeout},
	} {
		if raw := os.Getenv(setting.name); raw != "" {
			seconds, err := strconv.ParseUint(raw, 10, 64)
			if err != nil || seconds == 0 || seconds > math.MaxInt64/uint64(time.Second) {
				return nil, fmt.Errorf("%s must be a positive whole number of seconds", setting.name)
			}
			*setting.timeout = time.Duration(seconds) * time.Second
		}
	}
	server.ReadHeaderTimeout = min(5*time.Second, server.ReadTimeout)
	return server, nil
}
