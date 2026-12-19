package main

import (
	"cmp"
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	site "github.com/mbriggs/grail/examples/guides/web"
	"github.com/mbriggs/grail/web"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	handler, err := site.Routes()
	if err != nil {
		log.Fatal(err)
	}
	// Keep the shop's default port available while reading the tutorial.
	addr := cmp.Or(os.Getenv("GRAIL_ADDR"), "127.0.0.1:4000")
	if err := web.Serve(ctx, &http.Server{Addr: addr, Handler: web.WithHealth(handler)}); err != nil {
		log.Fatal(err)
	}
}
