// Command mailers serves synthetic email previews on loopback.
package main

import (
	"log/slog"
	"os"

	"github.com/mbriggs/grail/examples/campfire/accounts"
)

func main() {
	if err := run(); err != nil {
		slog.Error("Mail previews stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	icon, err := os.ReadFile("web/assets/app-icon-192.png")
	if err != nil {
		return err
	}
	messages, err := accounts.MailPreviews(os.DirFS("accounts"), icon)
	if err != nil {
		return err
	}
	return messages.Serve()
}
