// Command mailers serves synthetic email previews on loopback.
package main

import (
	"log/slog"
	"os"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/mailer/preview"
)

func main() {
	messages, err := previews()
	if err == nil {
		err = messages.Serve()
	}
	if err != nil {
		slog.Error("Mail previews stopped", "error", err)
		os.Exit(1)
	}
}

func previews() (preview.Catalog, error) {
	icon, err := os.ReadFile("web/assets/app-icon-192.png")
	if err != nil {
		return nil, err
	}
	return accounts.MailPreviews(os.DirFS("accounts"), icon)
}
