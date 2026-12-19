// Command mailers serves synthetic email previews on loopback.
package main

import (
	"log"

	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/preview"
)

func main() {
	m := inventory.RestockMailer{Origin: "https://store.example.org", From: "alerts@example.org"}
	msg, err := m.Sample()
	if err != nil {
		log.Fatal(err)
	}
	log.Fatal(preview.Serve(map[string]mailer.Message{"restock": msg}))
}
