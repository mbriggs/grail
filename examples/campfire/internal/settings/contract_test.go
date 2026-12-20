package settings

import (
	"testing"
)

func TestMailDisabled(t *testing.T) {
	t.Setenv("MAX_ATTACHMENT_SIZE", "")
	t.Setenv("RESET_KEY", "invalid")
	t.Setenv("SMTP_ENABLED", "false")
	if _, err := Load(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SMTP_ENABLED", "true")
	if _, err := Load(); err == nil {
		t.Fatal("accepted invalid reset key")
	}
}
