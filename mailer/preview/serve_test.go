package preview_test

import (
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/preview"
	"strings"
	"testing"
)

func TestInvalidPreviewBeforeListen(t *testing.T) {
	if err := preview.Serve(map[string]mailer.Message{"": {}}); err == nil || !strings.Contains(err.Error(), "missing message name") {
		t.Fatal(err)
	}
}
