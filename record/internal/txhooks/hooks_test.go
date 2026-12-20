package txhooks

import (
	"errors"
	"testing"
)

func TestSavepointCallbacks(t *testing.T) {
	var root Hooks
	var events string
	for _, name := range []string{"first", "discard", "last"} {
		child := root.Child()
		scope := New(&child, errors.New("closed"))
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
	if events != "firstlast" {
		t.Fatal(events)
	}
}
