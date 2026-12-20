// Command mailers serves synthetic email previews on loopback.
package main

import (
	"log/slog"
	"os"

	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/preview"
)

func main() {
	if err := previews().Serve(); err != nil {
		slog.Error("Mail previews stopped", "error", err)
		os.Exit(1)
	}
}

func previews() preview.Catalog {
	m := inventory.RestockMailer{Origin: "https://store.example.org", From: "alerts@example.org"}
	return preview.Catalog{
		"restock": func() (mailer.Message, error) { return m.Sample(os.DirFS("inventory")) },
	}
}
