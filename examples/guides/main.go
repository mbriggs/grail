package main

import (
	"cmp"
	"context"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	site "github.com/mbriggs/grail/examples/guides/web"
	"github.com/mbriggs/grail/web"
)

var exportDir = flag.String("export", "", "write the static site to a new directory and exit")

func main() {
	flag.Parse()
	if err := run(); err != nil {
		slog.Error("guides stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	if *exportDir != "" {
		return site.Export(*exportDir)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	handler, err := site.Routes()
	if err != nil {
		return err
	}
	// Keep the shop's default port available while reading the tutorial.
	addr := cmp.Or(os.Getenv("GRAIL_ADDR"), "127.0.0.1:4000")
	server := http.Server{Addr: addr, Handler: web.WithHealth(handler), ReadHeaderTimeout: 5 * time.Second}
	return web.Serve(ctx, &server)
}
