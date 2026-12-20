package deliveries

import (
	"fmt"
	"io"
	"net/mail"
	"strings"
)

func addresses(list []mail.Address) string {
	names := make([]string, len(list))
	for i, a := range list {
		names[i] = a.Address
	}
	return strings.Join(names, ", ")
}

func writePreview(out io.Writer, recipient string, to, cc []mail.Address, subject, body string) error {
	if len(to) > 0 {
		recipient = addresses(to)
	}
	if len(cc) > 0 {
		recipient += "\nCc: " + addresses(cc)
	}
	_, err := fmt.Fprintf(out, "To: %s\nSubject: %s\n%s\n\n", recipient, subject, body)
	return err
}
