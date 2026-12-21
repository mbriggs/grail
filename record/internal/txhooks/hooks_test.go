package txhooks

import (
	"errors"
	"testing"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/testcases"
)

func TestSavepointCallbacks(t *testing.T) {
	var root Hooks
	var events string
	for _, name := range []string{"first", "discard", "last"} {
		child := root.Child()
		scope := NewScope(&child, errors.New("closed"))
		if err := scope.AfterCommit(func() { events += name }); err != nil {
			t.Fatal(err)
		}
		if name == "discard" {
			child.Rollback()
		} else {
			child.Commit()
		}
	}
	if events != "" {
		t.Fatalf("ran before commit: %q", events)
	}
	root.Commit()
	testcases.PanicsAs[assert.Violation](t, root.Rollback)
	var aborted Hooks
	aborted.Rollback()
	testcases.PanicsAs[assert.Violation](t, aborted.Commit)
	if events != "firstlast" {
		t.Fatal(events)
	}
}
