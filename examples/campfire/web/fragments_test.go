package web

import (
	"crypto/sha256"
	"strings"
	"sync"
	"testing"

	"grail/examples/campfire/chat"
)

func TestEditedMessageFragments(t *testing.T) {
	fragments.Clear()
	t.Cleanup(fragments.Clear)
	first := chat.Message{ID: 42, BodyHtml: "<strong>before</strong>"}
	edit := first
	edit.BodyHtml = "<em>after</em><script>ignored()</script>"
	before, after := formatted(first), formatted(edit)
	if !strings.Contains(string(before), "before") || !strings.Contains(string(after), "after") || strings.Contains(string(after), "script") {
		t.Fatal(before, after)
	}
	old := sha256.Sum256([]byte(first.BodyHtml))
	if _, hit := fragments.WithVersion(string(old[:])).Get("42"); hit {
		t.Fatal("edit left a second cache entry")
	}
	if got, hit := fragments.Get("42"); !hit || got != after {
		t.Fatal(got, hit)
	}
	// Different snapshots of the same message may render concurrently. Each
	// response must match its own input even when the last writer is older.
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 30 {
				if formatted(first) != before || formatted(edit) != after {
					t.Error("cross-version fragment")
					return
				}
			}
		})
	}
	wg.Wait()
}
