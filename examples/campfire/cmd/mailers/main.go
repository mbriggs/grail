// Command mailers serves synthetic email previews on loopback.
package main

import (
	"log"
	"os"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/mailer/preview"
)

func main() {
	icon, err := os.ReadFile("web/assets/app-icon-192.png")
	if err != nil {
		log.Fatal(err)
	}
	messages, err := accounts.MailPreviews(icon)
	if err != nil {
		log.Fatal(err)
	}
	log.Fatal(preview.Serve(messages))
}
