package mailer

import (
	"fmt"
	"strings"
)

func (m Message) checkHeaders() error {
	if err := m.checkThread(); err != nil {
		return err
	}
	seen := make(map[string]bool, len(m.Headers))
	for i, h := range m.Headers {
		// RFC 5322 limits each line to 998 bytes before CRLF. Never put
		// a rejected value (which might carry a token) in a diagnostic.
		if len(h.Name)+2+len(h.Value) > 998 || !headerName(h.Name) || !headerValue(h.Value) {
			return fmt.Errorf("mailer: invalid additional header %d", i+1)
		}
		key := strings.ToLower(h.Name)
		if reservedHeader(key) || seen[key] {
			return fmt.Errorf("mailer: reserved or repeated additional header %d", i+1)
		}
		seen[key] = true
	}
	return nil
}

func headerName(s string) bool {
	if s == "" || s[0] == '-' || s[len(s)-1] == '-' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

func headerValue(s string) bool {
	return s != "" && strings.TrimSpace(s) == s && printable(s) && !nonASCII(s)
}

func reservedHeader(key string) bool {
	switch key {
	case "from", "to", "cc", "bcc", "sender", "reply-to", "subject", "message-id", "date",
		"auto-submitted", "references", "in-reply-to", "mime-version", "return-path", "received",
		"delivered-to", "authentication-results", "dkim-signature", "received-spf", "errors-to":
		return true
	}
	return strings.HasPrefix(key, "content-") || strings.HasPrefix(key, "resent-") || strings.HasPrefix(key, "arc-")
}
