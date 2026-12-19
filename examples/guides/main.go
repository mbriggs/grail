package main

import (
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
	if err := web.Serve(ctx, &http.Server{Handler: web.WithHealth(handler)}); err != nil {
		log.Fatal(err)
	}
}
