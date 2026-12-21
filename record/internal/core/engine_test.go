package core

import (
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/testcases"
)

func TestEngineBoundary(t *testing.T) {
	store := StoreFor[int, int]{keys: []string{"id"}, writable: []string{"title"}}
	if _, err := store.key(nil); err == nil {
		t.Fatal("invalid key")
	}
	if _, err := store.key([]any{1}); err != nil {
		t.Fatal(err)
	}
	good := []Assignment[int]{arel.Column[*int, any]("title").Set("new")}
	if _, _, err := store.prepareFields(good, true); err != nil {
		t.Fatal(err)
	}
	fields := []Assignment[int]{arel.Column[*int, any]("id").Set(1)}
	if _, _, err := store.prepareFields(fields, true); err == nil {
		t.Fatal("unwritable field accepted")
	}
	testcases.PanicsAs[assert.Violation](t, func() { store.checkPrepared(fields, map[string]bool{"id": true}) })
}
