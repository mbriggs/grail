package preview_test

import (
	"strings"
	"testing"

	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/preview"
)

func TestInvalidPreviewBeforeListen(t *testing.T) {
	if err := preview.Serve(map[string]mailer.Message{"": {}}); err == nil || !strings.Contains(err.Error(), "missing message name") {
		t.Fatal(err)
	}
	catalog := preview.Catalog{"receipt": nil}
	if err := catalog.Serve(); err == nil || !strings.Contains(err.Error(), `missing name or loader for "receipt"`) {
		t.Fatal("server accepted an incomplete catalog", err)
	}
}
