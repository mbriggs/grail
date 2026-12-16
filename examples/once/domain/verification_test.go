package domain

import (
	"strings"
	"testing"
	"time"
)

func TestVerificationExpiry(t *testing.T) {
	links, err := NewInvitationsByMail(strings.Repeat("da", 32))
	if err != nil {
		t.Fatal(err)
	}
	v := verification{"me@example.org", "code"}
	token, err := links.links.EncryptURL(v, time.Now().Add(-time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if links.Address(v.Code, token) != "" {
		t.Fatal("accepted expired address")
	}
}
