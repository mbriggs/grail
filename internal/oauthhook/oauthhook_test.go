package oauthhook_test

import (
	"testing"

	"github.com/mbriggs/grail/internal/oauthhook"
	_ "github.com/mbriggs/grail/oauth"
)

func TestDocuments(t *testing.T) {
	t.Parallel()
	if oauthhook.Documents == nil {
		t.Fatal("package oauth didn't set it")
	}
}
