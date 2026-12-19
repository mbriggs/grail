// Package settings reads the policies shared by the web server and worker.
package settings

import (
	"fmt"
	"os"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
)

type Settings struct {
	MailLinks accounts.MailLinks
	FileLimit chat.AttachmentLimit
}

func Load() (Settings, error) {
	limit, err := chat.AttachmentSize(os.Getenv("MAX_ATTACHMENT_SIZE"))
	if err != nil {
		return Settings{}, err
	}
	var key string
	if os.Getenv("SMTP_ENABLED") != "false" {
		key = os.Getenv("RESET_KEY")
	}
	links, err := accounts.NewMailLinks(key)
	if err != nil {
		return Settings{}, fmt.Errorf("RESET_KEY must be a hex-encoded 32-byte key: %w", err)
	}
	return Settings{MailLinks: links, FileLimit: limit}, nil
}
